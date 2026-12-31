package ext_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"cella/internal/core/ext"
)

type stubSession struct {
	kind ext.DocKind
}

func (s *stubSession) Kind() ext.DocKind { return s.kind }
func (s *stubSession) Close() error      { return nil }

type stubFactory struct {
	kind ext.DocKind
	exts []string
}

func (f stubFactory) DocKind() ext.DocKind { return f.kind }
func (f stubFactory) Extensions() []string { return f.exts }
func (f stubFactory) Open(ext.ContentSource) (ext.DocSession, error) {
	return &stubSession{kind: f.kind}, nil
}

type stubExtractor struct {
	exts  []string
	title string
}

func (e stubExtractor) Extensions() []string { return e.exts }
func (e stubExtractor) Extract(ext.ContentSource) (ext.ExtractedDoc, error) {
	return ext.ExtractedDoc{Title: e.title}, nil
}

type stubExtension struct {
	manifest     ext.Manifest
	activateErr  error
	deactivated  int
	ctx          context.Context
	savedHost    ext.Host
	onActivate   func(ctx context.Context, host ext.Host)
	onDeactivate func()
}

func (s *stubExtension) Manifest() ext.Manifest { return s.manifest }
func (s *stubExtension) Activate(ctx context.Context, host ext.Host) error {
	s.ctx = ctx
	s.savedHost = host
	if s.onActivate != nil {
		s.onActivate(ctx, host)
	}
	return s.activateErr
}
func (s *stubExtension) Deactivate() error {
	s.deactivated++
	if s.onDeactivate != nil {
		s.onDeactivate()
	}
	return nil
}

func TestRegistryLifecycleIsolationAndCancellation(t *testing.T) {
	reg := ext.NewRegistry()

	coreExt := &stubExtension{
		manifest: ext.Manifest{
			ID:             "markdown",
			Name:           "Markdown",
			DefaultEnabled: true,
			Core:           true,
			Extensions:     []string{".md"},
		},
		onActivate: func(_ context.Context, host ext.Host) {
			host.RegisterSessionFactory(stubFactory{kind: "markdown", exts: []string{".md"}})
			host.RegisterIndexExtractor(stubExtractor{exts: []string{".md"}, title: "md"})
			host.RegisterCommand(ext.CommandSpec{ID: "md.toggle-source", Title: "切换源码视图"})
			host.RegisterCreator(ext.CreatorSpec{ID: "md.new", Title: "新建笔记", DefaultExt: ".md"})
		},
	}

	optExt := &stubExtension{
		manifest: ext.Manifest{
			ID:         "database",
			Name:       "Database",
			Extensions: []string{".db.json"},
		},
		onActivate: func(_ context.Context, host ext.Host) {
			host.RegisterSessionFactory(stubFactory{kind: "database", exts: []string{".db.json"}})
			host.RegisterIndexExtractor(stubExtractor{exts: []string{".db.json"}, title: "db"})
			host.RegisterCommand(ext.CommandSpec{ID: "db.new", Title: "新建数据库"})
		},
	}

	if err := reg.Register(coreExt); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(optExt); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(coreExt); !errors.Is(err, ext.ErrDuplicateExtension) {
		t.Fatalf("expected ErrDuplicateExtension, got %v", err)
	}

	// 未启用前零暴露。
	if len(reg.Commands()) != 0 || len(reg.Creators()) != 0 {
		t.Fatalf("disabled extensions leaked slots")
	}

	ctx := t.Context()
	if err := reg.Enable(ctx, "markdown"); err != nil {
		t.Fatal(err)
	}
	// Activate 返回后封口 Host，迟到注册必须被忽略。
	coreExt.savedHost.RegisterCommand(ext.CommandSpec{ID: "md.late", Title: "迟到命令"})
	if len(reg.Commands()) != 1 {
		t.Fatalf("sealed host accepted late registration: %+v", reg.Commands())
	}
	// 纯点文件（无主干名）不可误命中后缀。
	if _, _, ok := reg.SessionFactoryForPath("notes/.md"); ok {
		t.Fatal("dotfile .md should not match markdown extension")
	}

	if err := reg.Disable("markdown"); !errors.Is(err, ext.ErrCoreExtension) {
		t.Fatalf("expected ErrCoreExtension, got %v", err)
	}

	if err := reg.Enable(ctx, "database"); err != nil {
		t.Fatal(err)
	}
	// 并发读写检查（-race）。
	var wg sync.WaitGroup
	wg.Go(func() {
		_, _, _ = reg.IndexExtractorForPath("books/list.db.json")
		_ = reg.Commands()
	})
	disableErr := reg.Disable("database")
	wg.Wait()
	if disableErr != nil {
		t.Fatal(disableErr)
	}

	// Disable 必须取消该扩展上下文并清空全部插槽。
	if optExt.ctx.Err() == nil {
		t.Fatal("Disable did not cancel extension context")
	}
	cmds := reg.Commands()
	if optExt.deactivated != 1 || len(cmds) != 1 || cmds[0].ID != "md.toggle-source" {
		t.Fatalf("disable cleanup incomplete: deactivated=%d cmds=%+v", optExt.deactivated, cmds)
	}

	// DeactivateAll 期间，在途激活应取消回滚，且新的 Enable 必须返回 ErrBusy。
	started := make(chan struct{})
	deactEntered := make(chan struct{})
	releaseDeact := make(chan struct{})
	slowExt := &stubExtension{
		manifest: ext.Manifest{ID: "slow", Name: "Slow"},
		onActivate: func(actCtx context.Context, _ ext.Host) {
			close(started)
			<-actCtx.Done()
		},
	}
	// 核心扩展最后停用，此时已处理的扩展仍不能重新激活。
	coreExt.onDeactivate = func() {
		close(deactEntered)
		<-releaseDeact
	}
	if err := reg.Register(slowExt); err != nil {
		t.Fatal(err)
	}
	var enableErr, deactErr error
	var eg sync.WaitGroup
	eg.Go(func() { enableErr = reg.Enable(ctx, "slow") })
	<-started
	eg.Go(func() { deactErr = reg.DeactivateAll() })
	<-deactEntered
	busyErr := reg.Enable(ctx, "database")
	close(releaseDeact)
	eg.Wait()
	if !errors.Is(busyErr, ext.ErrBusy) {
		t.Fatalf("Enable during DeactivateAll err = %v, want ErrBusy", busyErr)
	}
	if deactErr != nil || !errors.Is(enableErr, context.Canceled) || slowExt.deactivated != 1 || len(reg.ActiveIDs()) != 0 {
		t.Fatalf("DeactivateAll: enableErr=%v deactErr=%v rollbacks=%d active=%v", enableErr, deactErr, slowExt.deactivated, reg.ActiveIDs())
	}
}

func TestLongestSuffixPriorityAndActivateRollback(t *testing.T) {
	reg := ext.NewRegistry()

	jsonExt := &stubExtension{
		manifest: ext.Manifest{ID: "json", Name: "JSON", Extensions: []string{".json"}},
		onActivate: func(_ context.Context, host ext.Host) {
			host.RegisterSessionFactory(stubFactory{kind: "json", exts: []string{".json"}})
			host.RegisterIndexExtractor(stubExtractor{exts: []string{".json"}, title: "json"})
		},
	}
	dbExt := &stubExtension{
		manifest: ext.Manifest{ID: "database", Name: "Database", Extensions: []string{".db.json"}},
		onActivate: func(_ context.Context, host ext.Host) {
			host.RegisterSessionFactory(stubFactory{kind: "database", exts: []string{".db.json"}})
			host.RegisterIndexExtractor(stubExtractor{exts: []string{".db.json"}, title: "db"})
		},
	}
	failingExt := &stubExtension{
		manifest:    ext.Manifest{ID: "broken", Name: "Broken"},
		activateErr: errors.New("boom"),
		onActivate: func(_ context.Context, host ext.Host) {
			host.RegisterCommand(ext.CommandSpec{ID: "broken.cmd", Title: "不应残留"})
		},
	}

	for _, extension := range []*stubExtension{jsonExt, dbExt, failingExt} {
		if err := reg.Register(extension); err != nil {
			t.Fatal(err)
		}
	}

	ctx := t.Context()
	if err := reg.Enable(ctx, "json"); err != nil {
		t.Fatal(err)
	}
	if err := reg.Enable(ctx, "database"); err != nil {
		t.Fatal(err)
	}

	f, extID, ok := reg.SessionFactoryForPath("books/reading.db.json")
	if !ok || extID != "database" || f.DocKind() != "database" {
		t.Fatalf("longest suffix match failed: extID=%q ok=%v", extID, ok)
	}
	ex, exID, ok := reg.IndexExtractorForPath("books/reading.db.json")
	if !ok || exID != "database" {
		t.Fatalf("extractor longest suffix match failed: extID=%q ok=%v", exID, ok)
	}
	doc, err := ex.Extract(ext.ContentSource{DocPath: "books/reading.db.json"})
	if err != nil || doc.Title != "db" {
		t.Fatalf("extracted title = %q, err = %v, want db", doc.Title, err)
	}

	if err := reg.Enable(ctx, "broken"); !errors.Is(err, failingExt.activateErr) {
		t.Fatalf("Enable(broken) = %v, want activation error", err)
	}
	if reg.IsEnabled("broken") || len(reg.Commands()) != 0 {
		t.Fatalf("failed activation must rollback state and slots")
	}
}
