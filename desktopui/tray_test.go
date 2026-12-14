package desktopui

import (
	"bytes"
	"context"
	"image/png"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"claudeprofiles/profiles"
)

func TestTrayIconIsTransparentTemplatePNG(t *testing.T) {
	icon, err := png.Decode(bytes.NewReader(trayIcon()))
	if err != nil {
		t.Fatal(err)
	}
	if icon.Bounds().Dx() != 64 || icon.Bounds().Dy() != 64 {
		t.Fatalf("unexpected icon dimensions: %v", icon.Bounds())
	}
	// A template image may only carry black with varying alpha; macOS recolors it for the menu bar.
	opaque := 0
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			r, g, b, alpha := icon.At(x, y).RGBA()
			if alpha > 0 && (r != 0 || g != 0 || b != 0) {
				t.Fatalf("pixel (%d, %d) is not black: RGBA (%d, %d, %d, %d)", x, y, r, g, b, alpha)
			}
			if alpha == 0xffff {
				opaque++
			}
		}
	}
	if _, _, _, alpha := icon.At(0, 0).RGBA(); alpha != 0 {
		t.Error("the corner should be transparent")
	}
	if opaque < 200 {
		t.Errorf("only %d opaque pixels; the icon would be too faint", opaque)
	}
}

// eventKind finds a platform event nsgotest does not export by its name, so that NSGo renumbering its
// events cannot make the test send a different one.
func eventKind(t *testing.T, name string) nsgotest.EventKind {
	t.Helper()
	for k := range 256 {
		if kind := nsgotest.EventKind(k); kind.String() == name {
			return kind
		}
	}
	t.Fatalf("NSGo reports no %s", name)
	return 0
}

func TestTrayWindowLifecycle(t *testing.T) {
	// The cards are laid out for a narrow column; full screen and zoom would only stretch them.
	if c := mainWindowConstraints(); c.MinWidth != 480 || c.MinHeight != 560 || c.MaxWidth != 600 || c.MaxHeight != 1100 ||
		!c.NoMaximize {
		t.Fatalf("main window constraints %+v", c)
	}
	// dock is the last Dock visibility the app asked for since it was last read: "shown", "hidden" or "".
	asked := ""
	setDockVisible = func(_ *core.Scope, on bool) { asked = map[bool]string{true: "shown", false: "hidden"}[on] }
	t.Cleanup(func() { setDockVisible = desktop.SetDockVisible })
	dock := func() string {
		state := asked
		asked = ""
		return state
	}
	var application *app
	var window *core.Window
	tester := nsgotest.StartApp(t, func(cx *core.Scope) {
		cx.SetMainView(func(cx *core.Scope) core.Node {
			window = cx.CurrentWindow()
			application = &app{
				cx: cx, busy: core.NewSignal(cx, false), blocked: core.NewSignal(cx, false),
				pending: core.NewSignal[*action](cx, nil), status: core.NewSignal(cx, ""),
				snapshot: core.NewSignal[*profiles.Snapshot](cx, nil),
			}
			application.attachTray()
			return core.Text{Content: "Fixture"}
		})
	}, nsgotest.Size(480, 760), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop}))
	if window == nil || application == nil {
		t.Fatal("main view did not receive its real window scope")
	}
	if tray := tester.Tray("index:0"); !tray.Template || len(tray.Icon) == 0 {
		t.Fatal("template tray icon missing")
	}
	if tester.CloseWindow() || window.Closed() || window.Visible() {
		t.Fatal("closing the window must hide it without destroying it")
	}
	if got := dock(); got != "hidden" {
		t.Fatalf("closing the window should remove the Dock icon, got %q", got)
	}
	tester.Report(nsgotest.Event{Kind: eventKind(t, "EventReopen")})
	if !window.Visible() || window.Closed() {
		t.Fatal("reopening the app did not restore the existing window")
	}
	if got := dock(); got != "shown" {
		t.Fatalf("reopening the app should bring back the Dock icon, got %q", got)
	}
	tester.CloseWindow()
	if got := dock(); got != "hidden" {
		t.Fatalf("closing the window again should remove the Dock icon, got %q", got)
	}
	tester.ClickTray("index:0", core.MouseButtonLeft)
	tester.ChoosePopup("显示主窗口")
	if !window.Visible() || window.Closed() {
		t.Fatal("tray action did not restore the existing window")
	}
	if got := dock(); got != "shown" {
		t.Fatalf("showing the window from the tray should bring back the Dock icon, got %q", got)
	}
	var menu []core.MenuItem
	tester.Post(func() {
		application.busy.Set(true)
		application.status.Set("正在切换账号…")
		menu = application.trayMenu(window, func() {})
	})
	tester.WaitUntil(3*time.Second, func() bool { return menu != nil })
	if menu[0].Label != "正在切换账号…" || !menu[0].Disabled {
		t.Fatalf("a running operation should lead the menu, got %q", menu[0].Label)
	}
	tester.ClickTray("index:0", core.MouseButtonLeft)
	tester.ChoosePopup("退出 Claude Desktop Profiles")
	if application.status.Get() != "操作进行中，请完成后退出" || window.Closed() || tester.Quits != 0 {
		t.Fatal("quit should preserve a running operation and explain why")
	}
}

func trayItem(t *testing.T, menu []core.MenuItem, label string) core.MenuItem {
	t.Helper()
	for _, item := range menu {
		if item.Label == label {
			return item
		}
	}
	labels := []string{}
	for _, item := range menu {
		labels = append(labels, item.Label)
	}
	t.Fatalf("tray item %q missing from %q", label, labels)
	return core.MenuItem{}
}

func TestTrayMenuListsAccountsAndAsksInTheWindow(t *testing.T) {
	t.Setenv("HOME", testHome(t))
	var application *app
	var window *core.Window
	tester := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		application, window = newApp(cx, pageFixture(), func(context.Context) error { return nil }), cx.CurrentWindow()
		return application.view()
	}, nsgotest.Size(480, 760))
	tester.WaitUntil(3*time.Second, func() bool { return tester.Exists("id:profile-personal") })
	var menu []core.MenuItem
	read := func() {
		tester.Post(func() { menu = application.trayMenu(window, func() {}) })
		tester.WaitUntil(3*time.Second, func() bool { return menu != nil })
	}
	read()
	active := trayItem(t, menu, "personal@example.com — 5 小时 78% · 每周 92%")
	if !active.Checkable || !active.Checked || menu[0].Label != active.Label {
		t.Fatal("the active account should come first with the check mark")
	}
	other := trayItem(t, menu, "work@example.com — 5 小时 26% · 每周 53%")
	if other.Checked || other.Disabled {
		t.Fatal("other accounts should be selectable and unchecked")
	}
	if sharing := trayItem(t, menu, "Code 会话共享"); !sharing.Checkable || !sharing.Checked {
		t.Fatal("the sharing item should reflect the current setting")
	}
	for _, label := range []string{"添加账号…", "打开 Claude Desktop", "在线刷新额度", "显示主窗口", "会话管理…", "设置…"} {
		trayItem(t, menu, label)
	}

	// The startup read may still be running; choices made while busy are ignored, as the cards' buttons are disabled.
	tester.WaitUntil(3*time.Second, func() bool { return !application.busy.Get() })
	ran := false
	tester.Post(func() { other.OnSelect(); ran = true })
	tester.WaitUntil(3*time.Second, func() bool { return ran })
	// A posted change reaches the native window on the next step.
	tester.Advance(100 * time.Millisecond)
	tester.Find("id:action-panel >> text:切换到 work@example.com？")
	menu = nil
	read()
	if !trayItem(t, menu, other.Label).Disabled {
		t.Fatal("accounts must not be switchable while a confirmation is open")
	}
}
