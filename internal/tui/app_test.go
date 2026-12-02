package tui

import (
	"errors"
	"strings"
	"testing"

	ast "github.com/albertocavalcante/go-bzlmod-ast"
	"github.com/albertocavalcante/go-bzlmod-ast/label"
	listpkg "github.com/charmbracelet/bubbles/list"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/albertocavalcante/bz/internal/module"
)

// testModuleFile creates a test module.File with the given name, version, and deps
func testModuleFile(name, version string, deps ...struct{ name, ver string }) *module.File {
	f := &module.File{}

	if name != "" {
		f.Module = &ast.ModuleDecl{
			Name:       label.MustModule(name),
			Version:    label.MustVersion(version),
			VersionArg: ast.StringArg{Value: version},
		}
	}

	for _, d := range deps {
		f.Deps = append(f.Deps, &ast.BazelDep{
			Name:       label.MustModule(d.name),
			Version:    label.MustVersion(d.ver),
			VersionArg: ast.StringArg{Value: d.ver},
		})
	}

	return f
}

func TestApp_WindowSizeMsg_BeforeListInitialized(t *testing.T) {
	t.Parallel()
	// This test ensures we don't panic when WindowSizeMsg arrives
	// before the list model is initialized (during StateLoading).

	app := NewApp()

	// Verify initial state
	if app.state != StateLoading {
		t.Errorf("expected initial state StateLoading, got %v", app.state)
	}

	// Send WindowSizeMsg while still in StateLoading - this should NOT panic
	msg := tea.WindowSizeMsg{Width: 100, Height: 50}
	model, _ := app.Update(msg)

	updatedApp, ok := model.(App)
	if !ok {
		t.Fatal("expected App model")
	}

	// Verify dimensions were stored
	if updatedApp.width != 100 {
		t.Errorf("expected width 100, got %d", updatedApp.width)
	}
	if updatedApp.height != 50 {
		t.Errorf("expected height 50, got %d", updatedApp.height)
	}

	// Verify still in loading state
	if updatedApp.state != StateLoading {
		t.Errorf("expected state StateLoading, got %v", updatedApp.state)
	}
}

func TestApp_WindowSizeMsg_AfterListInitialized(t *testing.T) {
	t.Parallel()
	app := NewApp()

	// Simulate DepsListedMsg to initialize the list
	depsMsg := DepsListedMsg{
		File: testModuleFile("test-module", "1.0.0",
			struct{ name, ver string }{"rules_go", "0.50.0"},
		),
	}
	model, _ := app.Update(depsMsg)
	app = model.(App)

	// Verify we're now in StateList
	if app.state != StateList {
		t.Errorf("expected state StateList, got %v", app.state)
	}

	// Now send WindowSizeMsg - should work without panic
	msg := tea.WindowSizeMsg{Width: 120, Height: 60}
	model, _ = app.Update(msg)
	updatedApp := model.(App)

	if updatedApp.width != 120 {
		t.Errorf("expected width 120, got %d", updatedApp.width)
	}
	if updatedApp.height != 60 {
		t.Errorf("expected height 60, got %d", updatedApp.height)
	}
}

func TestApp_DepsListedMsg_AppliesStoredDimensions(t *testing.T) {
	t.Parallel()
	app := NewApp()

	// First, send WindowSizeMsg to store dimensions
	sizeMsg := tea.WindowSizeMsg{Width: 100, Height: 50}
	model, _ := app.Update(sizeMsg)
	app = model.(App)

	// Verify dimensions stored
	if app.width != 100 || app.height != 50 {
		t.Errorf("expected dimensions 100x50, got %dx%d", app.width, app.height)
	}

	// Now send DepsListedMsg
	depsMsg := DepsListedMsg{
		File: testModuleFile("test-module", "1.0.0"),
	}
	model, _ = app.Update(depsMsg)
	app = model.(App)

	// Verify state changed to StateList
	if app.state != StateList {
		t.Errorf("expected state StateList, got %v", app.state)
	}

	// The list should have been initialized with the stored dimensions
	// (We verify no panic occurred and state transitioned correctly)
}

func TestApp_ErrMsg_TransitionsToErrorState(t *testing.T) {
	t.Parallel()
	app := NewApp()

	errMsg := ErrMsg{Err: errTest}
	model, _ := app.Update(errMsg)
	app = model.(App)

	if app.state != StateError {
		t.Errorf("expected state StateError, got %v", app.state)
	}
	if !errors.Is(app.err, errTest) {
		t.Errorf("expected error %v, got %v", errTest, app.err)
	}
}

func TestApp_KeyQuitAndCtrlC_ReturnQuitCmd(t *testing.T) {
	t.Parallel()
	app := NewApp()

	tests := []tea.KeyMsg{
		{Type: tea.KeyRunes, Runes: []rune("q")},
		{Type: tea.KeyCtrlC},
	}

	for _, keyMsg := range tests {
		model, cmd := app.Update(keyMsg)
		updated := model.(App)
		if updated.state != StateLoading {
			t.Fatalf("state changed unexpectedly for key %q: %v", keyMsg.String(), updated.state)
		}

		if cmd == nil {
			t.Fatalf("expected quit cmd for key %q", keyMsg.String())
		}
		if _, ok := cmd().(tea.QuitMsg); !ok {
			t.Fatalf("expected tea.QuitMsg for key %q", keyMsg.String())
		}
	}
}

func TestApp_KeyQ_InListFilterInput_DoesNotQuit(t *testing.T) {
	t.Parallel()
	app := NewApp()

	model, _ := app.Update(DepsListedMsg{
		File: testModuleFile("demo", "1.0.0",
			struct{ name, ver string }{"rules_go", "0.50.0"},
		),
	})
	app = model.(App)
	app.list.list.SetFilterState(listpkg.Filtering)

	model, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	updated := model.(App)

	if updated.state != StateList {
		t.Fatalf("expected state StateList, got %v", updated.state)
	}
	if updated.list.quitting {
		t.Fatal("expected list not to quit while setting filter")
	}
	if got := updated.list.list.FilterValue(); got != "q" {
		t.Fatalf("FilterValue() = %q, want %q", got, "q")
	}
	if cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("unexpected tea.QuitMsg from q while setting filter")
		}
	}
}

func TestApp_ListSelection_TransitionsToInfoState(t *testing.T) {
	t.Parallel()
	app := NewApp()

	model, _ := app.Update(DepsListedMsg{
		File: testModuleFile("demo", "1.0.0",
			struct{ name, ver string }{"rules_go", "0.50.0"},
			struct{ name, ver string }{"gazelle", "0.38.0"},
		),
	})
	app = model.(App)

	model, _ = app.Update(tea.KeyMsg{Type: tea.KeyDown})
	app = model.(App)

	model, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = model.(App)
	if cmd == nil {
		t.Fatal("expected command on enter selection")
	}

	msg := cmd()
	selectedMsg, ok := msg.(ModuleSelectedMsg)
	if !ok {
		t.Fatalf("expected ModuleSelectedMsg, got %T", msg)
	}
	if selectedMsg.Item.name != "gazelle" {
		t.Fatalf("selected item = %q, want %q", selectedMsg.Item.name, "gazelle")
	}

	model, _ = app.Update(msg)
	app = model.(App)
	if app.state != StateInfo {
		t.Fatalf("expected state StateInfo, got %v", app.state)
	}
	view := app.View()
	if !strings.Contains(view, "gazelle") {
		t.Fatalf("info view missing selected module name: %q", view)
	}
	if !strings.Contains(view, "Selected dependency from MODULE.bazel") {
		t.Fatalf("info view missing selected dependency marker: %q", view)
	}

	model, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
	app = model.(App)
	if app.state != StateList {
		t.Fatalf("expected state StateList after back, got %v", app.state)
	}
}

func TestApp_SearchFlow_TransitionsAndBackNavigation(t *testing.T) {
	t.Parallel()
	app := NewApp()

	model, _ := app.Update(DepsListedMsg{
		File: testModuleFile("demo", "1.0.0",
			struct{ name, ver string }{"rules_go", "0.50.0"},
			struct{ name, ver string }{"gazelle", "0.38.0"},
		),
	})
	app = model.(App)
	if app.state != StateList {
		t.Fatalf("expected state StateList, got %v", app.state)
	}

	model, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("s")})
	app = model.(App)
	if app.state != StateSearch {
		t.Fatalf("expected state StateSearch after search key, got %v", app.state)
	}
	if cmd == nil {
		t.Fatal("expected search command after search key")
	}

	model, _ = app.Update(SearchResultsMsg{
		Query: "rules_go",
		Results: []ModuleResult{
			{Name: "rules_go", Version: "0.51.0"},
		},
	})
	app = model.(App)
	if app.state != StateSearch {
		t.Fatalf("expected state StateSearch after results, got %v", app.state)
	}
	if got := app.list.list.Title; !strings.Contains(got, "Search: rules_go") {
		t.Fatalf("search list title = %q, want query title", got)
	}

	model, cmd = app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = model.(App)
	if cmd == nil {
		t.Fatal("expected selection command in search state")
	}

	msg := cmd()
	if _, ok := msg.(ModuleSelectedMsg); !ok {
		t.Fatalf("expected ModuleSelectedMsg, got %T", msg)
	}
	model, _ = app.Update(msg)
	app = model.(App)
	if app.state != StateInfo {
		t.Fatalf("expected state StateInfo after select, got %v", app.state)
	}

	model, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
	app = model.(App)
	if app.state != StateSearch {
		t.Fatalf("expected state StateSearch after first back, got %v", app.state)
	}

	model, _ = app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
	app = model.(App)
	if app.state != StateList {
		t.Fatalf("expected state StateList after second back, got %v", app.state)
	}
}

func TestApp_DepsListedMsg_UsesFallbackTitleWithoutModuleName(t *testing.T) {
	t.Parallel()
	app := NewApp()

	msg := DepsListedMsg{
		File: testModuleFile("", "",
			struct{ name, ver string }{"rules_go", "0.50.0"},
		),
	}
	model, _ := app.Update(msg)
	updated := model.(App)

	if updated.state != StateList {
		t.Fatalf("expected state StateList, got %v", updated.state)
	}
	if got := updated.list.list.Title; got != "Dependencies" {
		t.Fatalf("list title = %q, want %q", got, "Dependencies")
	}
}

func TestApp_ModuleInfoMsg_TransitionsToInfoState(t *testing.T) {
	t.Parallel()
	app := NewApp()

	model, _ := app.Update(ModuleInfoMsg{
		File: testModuleFile("rules_go", "0.50.0"),
	})
	updated := model.(App)

	if updated.state != StateInfo {
		t.Fatalf("expected state StateInfo, got %v", updated.state)
	}
	view := updated.View()
	if !strings.Contains(view, "rules_go") {
		t.Fatalf("info view missing module name: %q", view)
	}
	if !strings.Contains(view, "Dependencies: 0") {
		t.Fatalf("info view missing dependency summary: %q", view)
	}
	if !strings.Contains(view, "Press b to go back, q to quit") {
		t.Fatalf("info view missing help text: %q", view)
	}
}

func TestApp_InfoBackNavigation_RestoresPreviousState(t *testing.T) {
	t.Parallel()
	app := NewApp()

	model, _ := app.Update(DepsListedMsg{
		File: testModuleFile("demo", "1.0.0",
			struct{ name, ver string }{"rules_go", "0.50.0"},
		),
	})
	app = model.(App)
	if app.state != StateList {
		t.Fatalf("expected state StateList, got %v", app.state)
	}

	model, _ = app.Update(ModuleInfoMsg{
		File: testModuleFile("rules_go", "0.50.0"),
	})
	app = model.(App)
	if app.state != StateInfo {
		t.Fatalf("expected state StateInfo, got %v", app.state)
	}

	model, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("b")})
	app = model.(App)
	if app.state != StateList {
		t.Fatalf("expected state StateList after back, got %v", app.state)
	}
	if cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("unexpected tea.QuitMsg from info back key")
		}
	}
}

func TestApp_ViewInfo_NoModuleData(t *testing.T) {
	t.Parallel()
	app := NewApp()

	model, _ := app.Update(ModuleInfoMsg{})
	view := model.(App).View()
	if !strings.Contains(view, "No module info available.") {
		t.Fatalf("info view missing empty-data text: %q", view)
	}
}

func TestApp_View_RendersLoadingAndError(t *testing.T) {
	t.Parallel()

	loading := NewApp().View()
	if !strings.Contains(loading, "Loading...") {
		t.Fatalf("loading view missing marker: %q", loading)
	}

	app := NewApp()
	model, _ := app.Update(ErrMsg{Err: errTest})
	errView := model.(App).View()
	if !strings.Contains(errView, "Error: test error") {
		t.Fatalf("error view missing error text: %q", errView)
	}
	if !strings.Contains(errView, "Press q to quit") {
		t.Fatalf("error view missing help text: %q", errView)
	}
}

func TestApp_View_RendersListAfterDepsListed(t *testing.T) {
	t.Parallel()
	app := NewApp()

	model, _ := app.Update(DepsListedMsg{
		File: testModuleFile("demo", "1.0.0",
			struct{ name, ver string }{"rules_go", "0.50.0"},
			struct{ name, ver string }{"gazelle", "0.38.0"},
		),
	})
	view := model.(App).View()

	if !strings.Contains(view, "rules_go") {
		t.Fatalf("list view missing dependency: %q", view)
	}
	if !strings.Contains(view, "gazelle") {
		t.Fatalf("list view missing dependency: %q", view)
	}
}

func TestApp_View_MissingModuleBootstrap(t *testing.T) {
	t.Parallel()
	app := NewApp()

	model, _ := app.Update(DepsListedMsg{
		File:          &module.File{},
		MissingModule: true,
	})
	updated := model.(App)

	if updated.state != StateList {
		t.Fatalf("expected state StateList, got %v", updated.state)
	}
	if !updated.missingModule {
		t.Fatal("expected missingModule = true")
	}

	view := updated.View()
	if !strings.Contains(view, "No MODULE.bazel found") {
		t.Fatalf("bootstrap view missing title: %q", view)
	}
	if !strings.Contains(view, "Press n to create MODULE.bazel, q to quit") {
		t.Fatalf("bootstrap view missing help text: %q", view)
	}
}

func TestApp_KeyN_WhenMissingModule_InitializesModule(t *testing.T) {
	origInitModuleCmd := initModuleCmd
	origListLocalDepsCmd := listLocalDepsCmd
	t.Cleanup(func() {
		initModuleCmd = origInitModuleCmd
		listLocalDepsCmd = origListLocalDepsCmd
	})

	initCalls := 0
	initModuleCmd = func(name, version string, force bool) tea.Cmd {
		initCalls++
		if name != "" {
			t.Fatalf("name = %q, want empty", name)
		}
		if version != module.DefaultModuleVersion {
			t.Fatalf("version = %q, want %q", version, module.DefaultModuleVersion)
		}
		if force {
			t.Fatal("force = true, want false")
		}
		return func() tea.Msg {
			return ModuleInitializedMsg{
				Name:    "demo_mod",
				Version: module.DefaultModuleVersion,
				Path:    "/tmp/work/MODULE.bazel",
			}
		}
	}

	listCalls := 0
	listLocalDepsCmd = func() tea.Cmd {
		listCalls++
		return func() tea.Msg {
			return DepsListedMsg{File: &module.File{}}
		}
	}

	app := NewApp()
	model, _ := app.Update(DepsListedMsg{
		File:          &module.File{},
		MissingModule: true,
	})
	app = model.(App)

	model, cmd := app.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("n")})
	app = model.(App)

	if cmd == nil {
		t.Fatal("expected init command")
	}
	if initCalls != 1 {
		t.Fatalf("initModuleCmd call count = %d, want 1", initCalls)
	}

	msg := cmd()
	if _, ok := msg.(ModuleInitializedMsg); !ok {
		t.Fatalf("expected ModuleInitializedMsg, got %T", msg)
	}

	model, nextCmd := app.Update(msg)
	app = model.(App)
	if app.state != StateLoading {
		t.Fatalf("expected state StateLoading, got %v", app.state)
	}
	if app.missingModule {
		t.Fatal("expected missingModule = false after init")
	}
	if nextCmd == nil {
		t.Fatal("expected reload command after init")
	}
	if listCalls != 1 {
		t.Fatalf("listLocalDepsCmd call count = %d, want 1", listCalls)
	}
}

var errTest = &testError{msg: "test error"}

type testError struct {
	msg string
}

func (e *testError) Error() string {
	return e.msg
}

func keyRunes(s string) tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)} }

func press(t *testing.T, app App, msgs ...tea.Msg) App {
	t.Helper()
	for _, m := range msgs {
		model, _ := app.Update(m)
		app = model.(App)
	}
	return app
}

func listedApp(t *testing.T) App {
	t.Helper()
	return press(t, NewApp(),
		tea.WindowSizeMsg{Width: 100, Height: 40},
		DepsListedMsg{File: testModuleFile("demo", "1.0.0",
			struct{ name, ver string }{"rules_go", "0.50.0"},
			struct{ name, ver string }{"gazelle", "0.38.0"},
		)},
	)
}

func TestApp_Slash_StartsListFilter(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t), keyRunes("/"))

	if app.state != StateList {
		t.Fatalf("state = %v, want StateList", app.state)
	}
	if !app.list.list.SettingFilter() {
		t.Fatal("expected list to be in filter input mode after /")
	}
	if got := app.list.list.Title; got != "demo - Dependencies" {
		t.Fatalf("title = %q", got)
	}
}

func TestApp_FilterInput_TypesNavigationAndSearchKeys(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t), keyRunes("/"), keyRunes("s"), keyRunes("b"), keyRunes("n"))

	if app.state != StateList {
		t.Fatalf("state = %v, want StateList", app.state)
	}
	if got := app.list.list.FilterValue(); got != "sbn" {
		t.Fatalf("FilterValue() = %q, want %q", got, "sbn")
	}
}

func TestApp_FilterInput_EscCancelsFilterOnly(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t), keyRunes("/"), keyRunes("g"), tea.KeyMsg{Type: tea.KeyEsc})

	if app.state != StateList {
		t.Fatalf("state = %v, want StateList", app.state)
	}
	if app.list.list.SettingFilter() || app.list.list.FilterValue() != "" {
		t.Fatalf("filter not cancelled: setting=%v value=%q", app.list.list.SettingFilter(), app.list.list.FilterValue())
	}
}

func TestApp_SearchBack_RestoresDependencyList(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t),
		keyDown(), keyRunes("s"),
		SearchResultsMsg{Query: "gazelle", Results: []ModuleResult{{Name: "gazelle", Version: "0.40.0"}}},
	)
	if got := app.list.list.Title; got != "Search: gazelle (1)" {
		t.Fatalf("search title = %q", got)
	}

	for _, back := range []tea.Msg{keyRunes("b"), tea.KeyMsg{Type: tea.KeyEsc}} {
		got := press(t, app, back)
		if got.state != StateList {
			t.Fatalf("state = %v, want StateList", got.state)
		}
		if title := got.list.list.Title; title != "demo - Dependencies" {
			t.Fatalf("title after back = %q, want dependency list", title)
		}
		if n := len(got.list.list.Items()); n != 2 {
			t.Fatalf("items after back = %d, want 2", n)
		}
		if sel, _ := got.list.list.SelectedItem().(ModuleItem); sel.name != "gazelle" {
			t.Fatalf("selection after back = %q, want gazelle", sel.name)
		}
		if !strings.Contains(got.View(), "demo - Dependencies") {
			t.Fatalf("view missing dependency title: %q", got.View())
		}
	}
}

func TestApp_SearchBack_RestoredListUsesCurrentSize(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t), keyRunes("s"),
		tea.WindowSizeMsg{Width: 60, Height: 20},
		keyRunes("b"),
	)
	if w, h := app.list.list.Width(), app.list.list.Height(); w != 56 || h != 16 {
		t.Fatalf("restored list size = %dx%d, want 56x16", w, h)
	}
}

func TestApp_ResizeDuringInfo_AppliesToList(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t), ModuleSelectedMsg{Item: ModuleItem{name: "gazelle"}})
	app = press(t, app, tea.WindowSizeMsg{Width: 60, Height: 20}, keyRunes("b"))

	if w, h := app.list.list.Width(), app.list.list.Height(); w != 56 || h != 16 {
		t.Fatalf("list size after resize in info = %dx%d, want 56x16", w, h)
	}
}

func TestApp_Info_DescribesSearchResultSource(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t), keyRunes("s"),
		SearchResultsMsg{Query: "rules_go", Results: []ModuleResult{{Name: "rules_go", Version: "0.51.0"}}},
		ModuleSelectedMsg{Item: ModuleItem{name: "rules_go", version: "0.51.0"}},
	)
	view := app.View()
	if strings.Contains(view, "from MODULE.bazel") {
		t.Fatalf("search result described as a MODULE.bazel dependency: %q", view)
	}
	if !strings.Contains(view, "Search result for rules_go") {
		t.Fatalf("info view missing search-result marker: %q", view)
	}
}

func keyDown() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyDown} }

func TestApp_FilterInput_EnterCommitsFilterWithoutOpeningInfo(t *testing.T) {
	t.Parallel()
	app := listedApp(t)
	model, _ := app.Update(keyRunes("/"))
	app = model.(App)
	model, _ = app.Update(keyRunes("g"))
	app = model.(App)
	model, cmd := app.Update(tea.KeyMsg{Type: tea.KeyEnter})
	app = model.(App)

	if cmd != nil {
		if _, ok := cmd().(ModuleSelectedMsg); ok {
			t.Fatal("enter while typing a filter opened Info")
		}
	}
	if app.state != StateList || app.list.list.SettingFilter() || !app.list.list.IsFiltered() {
		t.Fatalf("state=%v setting=%v filtered=%v, want list with applied filter", app.state, app.list.list.SettingFilter(), app.list.list.IsFiltered())
	}
}

func TestApp_LateSearchResults_AfterBackAreIgnored(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t), keyRunes("s"), keyRunes("b"),
		SearchResultsMsg{Query: "gazelle", Results: []ModuleResult{{Name: "gazelle", Version: "0.40.0"}}},
	)
	if app.state != StateList {
		t.Fatalf("state = %v, want StateList", app.state)
	}
	if got := app.list.list.Title; got != "demo - Dependencies" {
		t.Fatalf("title = %q, want dependency list", got)
	}
}

func TestApp_CtrlC_QuitsWhileFiltering(t *testing.T) {
	t.Parallel()
	app := press(t, listedApp(t), keyRunes("/"))
	_, cmd := app.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if cmd == nil {
		t.Fatal("expected quit command")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatal("ctrl+c while filtering did not quit")
	}
}
