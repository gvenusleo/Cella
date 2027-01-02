package index

import (
	"bytes"
	"encoding/binary"
	json "encoding/json/v2"
	"errors"
	"fmt"
	"hash/crc32"
	"maps"
	"os"
	"slices"
	"unicode/utf8"

	"cella/internal/core/ext"
	"cella/internal/core/vault"
)

const (
	// SnapshotFileName 是 Vault 内 .cella/ 下持久化磁盘基准索引的紧凑二进制文件名。
	SnapshotFileName = "index.bin"

	snapshotMagic         = "CLIX"
	snapshotVersion       = uint32(1)
	snapshotHeaderBytes   = 16
	maxSnapshotBytes      = 128 << 20
	maxSnapshotItemCount  = 500_000
	maxSnapshotTotalItems = 2_000_000
	maxSnapshotPrealloc   = 4096
)

var (
	// ErrSnapshotCorrupt 表示 .cella/index.bin 损坏、被截断或校验和失败，调用方应重建索引。
	ErrSnapshotCorrupt = errors.New("index: 快照文件损坏或格式不兼容")
)

// DiskSnapshot 保存磁盘基准层的只读浅拷贝，可在主线程极快拍出后移交后台 goroutine 序列化与计算 CRC32。
type DiskSnapshot struct {
	allFiles map[string]FileEntry
	diskDocs map[string]*docRecord
}

// ExportDiskSnapshot 拍出仅含磁盘基准层（allFiles + diskDocs，绝不含 overlayDocs）的不可变快照。
func (idx *Index) ExportDiskSnapshot() DiskSnapshot {
	return DiskSnapshot{
		allFiles: maps.Clone(idx.allFiles),
		diskDocs: mapsCloneRecords(idx.diskDocs),
	}
}

// MarshalDiskSnapshot 仅序列化磁盘基准层（allFiles + diskDocs），绝不包含未保存的 overlayDocs。
func (idx *Index) MarshalDiskSnapshot() ([]byte, error) {
	return MarshalSnapshot(idx.ExportDiskSnapshot())
}

// MarshalSnapshot 将不可变 DiskSnapshot 编码为带魔数、版本与 CRC32 校验的二进制字节（可安全在后台协程执行）。
func MarshalSnapshot(snap DiskSnapshot) ([]byte, error) {
	var buf bytes.Buffer
	// 预留 16 字节头槽位，写完载荷后就地回填头信息，消除整包二次拷贝分配。
	buf.Write(make([]byte, snapshotHeaderBytes))

	// 1. 全部文件表（有序写出，保证二进制输出确定性）。
	filePaths := make([]string, 0, len(snap.allFiles))
	for p := range snap.allFiles {
		filePaths = append(filePaths, p)
	}
	slices.Sort(filePaths)
	writeUvarint(&buf, uint64(len(filePaths)))
	for _, p := range filePaths {
		fe := snap.allFiles[p]
		writeString(&buf, fe.Path)
		writeVarint(&buf, fe.Size)
		writeVarint(&buf, fe.ModTimeUnixNano)
		buf.Write(fe.SHA256[:])
	}

	// 2. 磁盘基准提取文档表（仅 diskDocs）。
	docPaths := make([]string, 0, len(snap.diskDocs))
	for p := range snap.diskDocs {
		docPaths = append(docPaths, p)
	}
	slices.Sort(docPaths)
	writeUvarint(&buf, uint64(len(docPaths)))
	for _, p := range docPaths {
		rec := snap.diskDocs[p]
		writeString(&buf, rec.Path)
		writeVarint(&buf, rec.Size)
		writeVarint(&buf, rec.ModTimeUnixNano)
		buf.Write(rec.SHA256[:])
		writeString(&buf, rec.Title)
		writeUvarint(&buf, uint64(rec.CJKChars))
		writeUvarint(&buf, uint64(rec.LatinWords))
		writeUvarint(&buf, uint64(rec.TotalChars))

		writeUvarint(&buf, uint64(len(rec.Aliases)))
		for _, a := range rec.Aliases {
			writeString(&buf, a)
		}

		writeUvarint(&buf, uint64(len(rec.Headings)))
		for _, h := range rec.Headings {
			writeUvarint(&buf, uint64(h.Level))
			writeString(&buf, h.Text)
			writeVarint(&buf, int64(h.ByteOffset))
		}

		writeUvarint(&buf, uint64(len(rec.Links)))
		for _, lk := range rec.Links {
			writeString(&buf, lk.Target)
			writeString(&buf, lk.Display)
			writeString(&buf, lk.Anchor)
			var flags byte
			if lk.Embed {
				flags |= 1
			}
			if lk.Wiki {
				flags |= 2
			}
			buf.WriteByte(flags)
			writeVarint(&buf, int64(lk.Start))
			writeVarint(&buf, int64(lk.End))
			writeVarint(&buf, int64(lk.TargetStart))
			writeVarint(&buf, int64(lk.TargetEnd))
			writeVarint(&buf, int64(lk.Line))
			writeString(&buf, lk.Context)
		}

		writeUvarint(&buf, uint64(len(rec.PlainSegments)))
		for _, seg := range rec.PlainSegments {
			writeVarint(&buf, int64(seg.BlockStart))
			writeString(&buf, seg.Text)
		}

		var propBytes []byte
		if len(rec.Properties) > 0 {
			var err error
			propBytes, err = json.Marshal(rec.Properties)
			if err != nil {
				return nil, err
			}
		}
		writeBytes(&buf, propBytes)
	}

	out := buf.Bytes()
	rawPayload := out[snapshotHeaderBytes:]
	copy(out[0:4], snapshotMagic)
	binary.LittleEndian.PutUint32(out[4:8], snapshotVersion)
	binary.LittleEndian.PutUint32(out[8:12], crc32.ChecksumIEEE(rawPayload))
	binary.LittleEndian.PutUint32(out[12:16], uint32(len(rawPayload)))
	return out, nil
}

// LoadDiskSnapshotData 从二进制快照字节恢复磁盘基准层；
// 遇魔数、版本、长度或 CRC32 校验失败立即返回 ErrSnapshotCorrupt，不污染现有内存状态。
func (idx *Index) LoadDiskSnapshotData(data []byte) error {
	if len(data) < snapshotHeaderBytes {
		return ErrSnapshotCorrupt
	}
	if string(data[0:4]) != snapshotMagic {
		return ErrSnapshotCorrupt
	}
	if binary.LittleEndian.Uint32(data[4:8]) != snapshotVersion {
		return ErrSnapshotCorrupt
	}
	wantCRC := binary.LittleEndian.Uint32(data[8:12])
	payloadLen := binary.LittleEndian.Uint32(data[12:16])
	if int(payloadLen) != len(data)-snapshotHeaderBytes {
		return ErrSnapshotCorrupt
	}
	payload := data[snapshotHeaderBytes:]
	if crc32.ChecksumIEEE(payload) != wantCRC {
		return ErrSnapshotCorrupt
	}

	r := &binReader{b: payload}

	fileCount, err := r.readCount(35)
	if err != nil {
		return ErrSnapshotCorrupt
	}
	files := make(map[string]FileEntry, min(fileCount, maxSnapshotPrealloc))
	for range fileCount {
		p, err := r.readString()
		if err != nil {
			return ErrSnapshotCorrupt
		}
		cleaned, err := vault.CleanDocPath(p)
		if err != nil || cleaned != p {
			return ErrSnapshotCorrupt
		}
		sz, err := r.readVarint()
		if err != nil || sz < 0 {
			return ErrSnapshotCorrupt
		}
		mt, err := r.readVarint()
		if err != nil {
			return ErrSnapshotCorrupt
		}
		sha, err := r.readSHA256()
		if err != nil {
			return ErrSnapshotCorrupt
		}
		files[p] = FileEntry{
			Path:            p,
			Size:            sz,
			ModTimeUnixNano: mt,
			SHA256:          sha,
		}
	}

	docCount, err := r.readCount(44)
	if err != nil {
		return ErrSnapshotCorrupt
	}
	docs := make(map[string]*docRecord, min(docCount, maxSnapshotPrealloc))
	var zeroSHA [32]byte
	for range docCount {
		rec, err := readDocRecord(r)
		if err != nil {
			return ErrSnapshotCorrupt
		}
		if _, exists := files[rec.Path]; !exists || rec.SHA256 == zeroSHA {
			return ErrSnapshotCorrupt
		}
		docs[rec.Path] = rec
	}
	if r.pos != len(r.b) {
		return ErrSnapshotCorrupt
	}

	// 解析完全成功后再原子切换内存基准层，保留尚未撤销的 overlayDocs（若有）。
	savedOverlays := mapsCloneRecords(idx.overlayDocs)
	idx.Reset()
	idx.allFiles = files
	idx.diskDocs = docs
	for p, rec := range idx.diskDocs {
		idx.upsertDocInverted(p, rec)
	}
	for p, rec := range savedOverlays {
		idx.overlayDocs[p] = rec
		idx.upsertDocInverted(p, rec)
	}
	idx.resolveGen++
	idx.contentGen++
	idx.pathIndexDirty = true
	idx.fullInLinksDirty = true
	return nil
}

// LoadSnapshot 经 Vault 安全句柄读取并恢复 .cella/index.bin；
// 文件不存在时返回 (false, nil)；若文件损坏或版本不兼容，自动删除损坏文件并返回 (false, ErrSnapshotCorrupt)。
func (idx *Index) LoadSnapshot(v *vault.Vault) (bool, error) {
	if v == nil {
		return false, nil
	}
	data, err := v.ReadMetaFile(SnapshotFileName, maxSnapshotBytes)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		_ = v.RemoveMetaFile(SnapshotFileName)
		return false, fmt.Errorf("%w: %v", ErrSnapshotCorrupt, err)
	}
	if err := idx.LoadDiskSnapshotData(data); err != nil {
		_ = v.RemoveMetaFile(SnapshotFileName)
		return false, err
	}
	return true, nil
}

// SaveSnapshotBytes 将 MarshalDiskSnapshot 生成的不可变快照字节经 Vault 原子写盘。
func SaveSnapshotBytes(v *vault.Vault, data []byte) error {
	if v == nil || len(data) == 0 {
		return nil
	}
	return v.WriteMetaFile(SnapshotFileName, data)
}

func readDocRecord(r *binReader) (*docRecord, error) {
	p, err := r.readString()
	if err != nil {
		return nil, err
	}
	cleaned, err := vault.CleanDocPath(p)
	if err != nil || cleaned != p {
		return nil, ErrSnapshotCorrupt
	}
	sz, err := r.readVarint()
	if err != nil || sz < 0 {
		return nil, ErrSnapshotCorrupt
	}
	mt, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	sha, err := r.readSHA256()
	if err != nil {
		return nil, err
	}
	title, err := r.readString()
	if err != nil {
		return nil, err
	}
	cjk, err := r.readUvarint()
	if err != nil {
		return nil, err
	}
	latin, err := r.readUvarint()
	if err != nil {
		return nil, err
	}
	total, err := r.readUvarint()
	if err != nil {
		return nil, err
	}

	aliasCnt, err := r.readCount(1)
	if err != nil {
		return nil, err
	}
	var aliases []string
	if aliasCnt > 0 {
		aliases = make([]string, 0, min(aliasCnt, maxSnapshotPrealloc))
		for range aliasCnt {
			a, err := r.readString()
			if err != nil {
				return nil, err
			}
			aliases = append(aliases, a)
		}
	}

	headCnt, err := r.readCount(3)
	if err != nil {
		return nil, err
	}
	var headings []ext.ExtractedHeading
	if headCnt > 0 {
		headings = make([]ext.ExtractedHeading, 0, min(headCnt, maxSnapshotPrealloc))
		for range headCnt {
			lvl, err := r.readUvarint()
			if err != nil || lvl > 6 {
				return nil, ErrSnapshotCorrupt
			}
			txt, err := r.readString()
			if err != nil {
				return nil, err
			}
			off, err := r.readVarint()
			if err != nil || off < 0 {
				return nil, ErrSnapshotCorrupt
			}
			headings = append(headings, ext.ExtractedHeading{
				Level:      int(lvl),
				Text:       txt,
				ByteOffset: int(off),
			})
		}
	}

	linkCnt, err := r.readCount(10)
	if err != nil {
		return nil, err
	}
	var links []ext.ExtractedLink
	if linkCnt > 0 {
		links = make([]ext.ExtractedLink, 0, min(linkCnt, maxSnapshotPrealloc))
		for range linkCnt {
			target, err := r.readString()
			if err != nil {
				return nil, err
			}
			display, err := r.readString()
			if err != nil {
				return nil, err
			}
			anchor, err := r.readString()
			if err != nil {
				return nil, err
			}
			flags, err := r.readByte()
			if err != nil {
				return nil, err
			}
			start, err := r.readVarint()
			if err != nil || start < 0 {
				return nil, ErrSnapshotCorrupt
			}
			end, err := r.readVarint()
			if err != nil || end < start {
				return nil, ErrSnapshotCorrupt
			}
			tStart, err := r.readVarint()
			if err != nil || tStart < 0 {
				return nil, ErrSnapshotCorrupt
			}
			tEnd, err := r.readVarint()
			if err != nil || tEnd < tStart {
				return nil, ErrSnapshotCorrupt
			}
			line, err := r.readVarint()
			if err != nil || line < 0 {
				return nil, ErrSnapshotCorrupt
			}
			ctxStr, err := r.readString()
			if err != nil {
				return nil, err
			}
			links = append(links, ext.ExtractedLink{
				Target:      target,
				Display:     display,
				Anchor:      anchor,
				Embed:       flags&1 != 0,
				Wiki:        flags&2 != 0,
				Start:       int(start),
				End:         int(end),
				TargetStart: int(tStart),
				TargetEnd:   int(tEnd),
				Line:        int(line),
				Context:     ctxStr,
			})
		}
	}

	segCnt, err := r.readCount(2)
	if err != nil {
		return nil, err
	}
	var segments []ext.PlainSegment
	if segCnt > 0 {
		segments = make([]ext.PlainSegment, 0, min(segCnt, maxSnapshotPrealloc))
		for range segCnt {
			bs, err := r.readVarint()
			if err != nil || bs < 0 {
				return nil, ErrSnapshotCorrupt
			}
			txt, err := r.readString()
			if err != nil {
				return nil, err
			}
			segments = append(segments, ext.PlainSegment{
				BlockStart: int(bs),
				Text:       txt,
			})
		}
	}

	propBytes, err := r.readBytes()
	if err != nil {
		return nil, err
	}
	var props map[string]any
	if len(propBytes) > 0 {
		var raw map[string]any
		if err := json.Unmarshal(propBytes, &raw); err != nil {
			return nil, err
		}
		props = normalizeJSONProps(raw)
	}

	return &docRecord{
		FileEntry: FileEntry{
			Path:            p,
			Size:            sz,
			ModTimeUnixNano: mt,
			SHA256:          sha,
		},
		Title:         title,
		Aliases:       aliases,
		Headings:      headings,
		Links:         links,
		Properties:    props,
		PlainSegments: segments,
		CJKChars:      int(cjk),
		LatinWords:    int(latin),
		TotalChars:    int(total),
	}, nil
}

func normalizeJSONProps(raw map[string]any) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]any, len(raw))
	for k, v := range raw {
		if arr, ok := v.([]any); ok {
			strs := make([]string, 0, len(arr))
			allStr := true
			for _, it := range arr {
				if s, ok := it.(string); ok {
					strs = append(strs, s)
				} else {
					allStr = false
					break
				}
			}
			if allStr {
				out[k] = strs
				continue
			}
		}
		out[k] = v
	}
	return out
}

func mapsCloneRecords(m map[string]*docRecord) map[string]*docRecord {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]*docRecord, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func writeUvarint(buf *bytes.Buffer, v uint64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutUvarint(tmp[:], v)
	buf.Write(tmp[:n])
}

func writeVarint(buf *bytes.Buffer, v int64) {
	var tmp [binary.MaxVarintLen64]byte
	n := binary.PutVarint(tmp[:], v)
	buf.Write(tmp[:n])
}

func writeString(buf *bytes.Buffer, s string) {
	writeUvarint(buf, uint64(len(s)))
	buf.WriteString(s)
}

func writeBytes(buf *bytes.Buffer, b []byte) {
	writeUvarint(buf, uint64(len(b)))
	buf.Write(b)
}

type binReader struct {
	b          []byte
	pos        int
	totalItems uint64
}

func (r *binReader) readUvarint() (uint64, error) {
	v, n := binary.Uvarint(r.b[r.pos:])
	if n <= 0 {
		return 0, ErrSnapshotCorrupt
	}
	r.pos += n
	return v, nil
}

func (r *binReader) readVarint() (int64, error) {
	v, n := binary.Varint(r.b[r.pos:])
	if n <= 0 {
		return 0, ErrSnapshotCorrupt
	}
	r.pos += n
	return v, nil
}

func (r *binReader) readCount(minItemBytes int) (int, error) {
	n, err := r.readUvarint()
	if err != nil || n > maxSnapshotItemCount {
		return 0, ErrSnapshotCorrupt
	}
	if minItemBytes > 0 {
		remain := uint64(len(r.b) - r.pos)
		if n > remain/uint64(minItemBytes) {
			return 0, ErrSnapshotCorrupt
		}
	}
	if r.totalItems+n > maxSnapshotTotalItems {
		return 0, ErrSnapshotCorrupt
	}
	r.totalItems += n
	return int(n), nil
}

func (r *binReader) readByte() (byte, error) {
	if r.pos >= len(r.b) {
		return 0, ErrSnapshotCorrupt
	}
	c := r.b[r.pos]
	r.pos++
	return c, nil
}

func (r *binReader) readBytes() ([]byte, error) {
	n, err := r.readUvarint()
	if err != nil || n > uint64(len(r.b)-r.pos) {
		return nil, ErrSnapshotCorrupt
	}
	out := r.b[r.pos : r.pos+int(n)]
	r.pos += int(n)
	return out, nil
}

func (r *binReader) readString() (string, error) {
	b, err := r.readBytes()
	if err != nil {
		return "", err
	}
	if !utf8.Valid(b) {
		return "", ErrSnapshotCorrupt
	}
	return string(b), nil
}

func (r *binReader) readSHA256() ([32]byte, error) {
	var out [32]byte
	if len(r.b)-r.pos < len(out) {
		return out, ErrSnapshotCorrupt
	}
	copy(out[:], r.b[r.pos:r.pos+len(out)])
	r.pos += len(out)
	return out, nil
}
