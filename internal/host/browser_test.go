package host

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestBuildLaunchArgsIncludesRequiredFlagsAndExcludesAutomation(t *testing.T) {
	profileDir := `C:\Users\demo\AppData\Local\WebEgg\gemini-cdp-profile`
	args := BuildLaunchArgs(profileDir, 9222)
	joined := strings.Join(args, " ")

	required := []string{
		"--app=" + GeminiAppURL,
		"--user-data-dir=" + profileDir,
		"--remote-debugging-port=9222",
		"--remote-debugging-address=127.0.0.1",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
	}
	for _, flag := range required {
		if !containsArg(args, flag) {
			t.Fatalf("missing required flag %q in %v", flag, args)
		}
	}
	if strings.Contains(joined, "--enable-automation") {
		t.Fatalf("must never include --enable-automation: %v", args)
	}
}

func TestResolveBrowserFromCandidatesOrder(t *testing.T) {
	dir := t.TempDir()
	chrome := filepath.Join(dir, "chrome.exe")
	edge := filepath.Join(dir, "msedge.exe")
	if err := os.WriteFile(edge, []byte("edge"), 0o600); err != nil {
		t.Fatal(err)
	}

	found, err := ResolveBrowserFromCandidates([]string{
		filepath.Join(dir, "missing.exe"),
		edge,
	}, os.Stat)
	if err != nil || found != edge {
		t.Fatalf("expected fallback to Edge %q, got %q (%v)", edge, found, err)
	}

	if err := os.WriteFile(chrome, []byte("chrome"), 0o600); err != nil {
		t.Fatal(err)
	}
	found, err = ResolveBrowserFromCandidates([]string{chrome, edge}, os.Stat)
	if err != nil || found != chrome {
		t.Fatalf("expected Chrome priority %q, got %q (%v)", chrome, found, err)
	}

	if _, err := ResolveBrowserFromCandidates([]string{filepath.Join(dir, "nope.exe")}, os.Stat); err == nil {
		t.Fatal("expected ErrNoBrowserFound when no browser exists")
	}
}

func TestHostStatePersistenceAndProbeCDP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/list" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`[{"id":"1","type":"page","url":"https://gemini.google.com/app","webSocketDebuggerUrl":"ws://127.0.0.1:9222/devtools/page/1"}]`))
	}))
	defer server.Close()

	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(parsed.Port())
	if err != nil {
		t.Fatal(err)
	}

	if !ProbeCDP(context.Background(), port) {
		t.Fatalf("ProbeCDP should succeed on mock /json/list port %d", port)
	}

	statePath := filepath.Join(t.TempDir(), "host-state.json")
	want := HostState{
		PID:         4242,
		Port:        port,
		BrowserPath: `C:\Program Files\Google\Chrome\Application\chrome.exe`,
		ProfileDir:  `C:\Users\demo\AppData\Local\WebEgg\gemini-cdp-profile`,
	}
	if err := SaveHostState(statePath, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadHostState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("host state mismatch: got %#v, want %#v", got, want)
	}
}

func TestCloseHostInvokesCDPCloseClearsStateAndResetsStatus(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "host-state.json")
	if err := SaveHostState(statePath, HostState{PID: 0, Port: 0, ProfileDir: dir}); err != nil {
		t.Fatal(err)
	}
	mgr := &Manager{
		status:    Status{State: StateReady, Hidden: true, ProfileDir: dir},
		statePath: statePath,
	}
	var called bool
	if err := mgr.CloseHost(context.Background(), nil, func(_ context.Context) error {
		called = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("expected CloseHost to call closeCDP")
	}
	if st := mgr.Status(); st.State != StateStopped || st.Hidden {
		t.Fatalf("expected stopped & unhidden status after CloseHost, got %#v", st)
	}
	if _, err := LoadHostState(statePath); err == nil {
		t.Fatal("expected host-state.json to be removed on CloseHost")
	}
}

func TestSetMetadataPreservesModelsWhenNil(t *testing.T) {
	mgr := &Manager{
		status: Status{
			State:        StateReady,
			CurrentModel: "Neon 高",
			Models: []ModelOption{
				{Name: "快速", Selected: false},
				{Name: "Neon 高", Selected: true},
			},
		},
	}
	mgr.SetMetadata("user@example.com", "快速", nil)
	st := mgr.Status()
	if st.AccountEmail != "user@example.com" || st.CurrentModel != "快速" {
		t.Fatalf("expected updated metadata, got %#v", st)
	}
	if len(st.Models) != 2 {
		t.Fatalf("expected cached models to be preserved when models=nil, got %#v", st.Models)
	}
	mgr.SetQuota(QuotaInfo{Plan: "Pro", Status: "limited"})
	mgr.SetAttachments([]string{"old.png"})
	mgr.SetMetadata("other@example.com", "", nil)
	st = mgr.Status()
	if st.Quota != (QuotaInfo{}) || st.CurrentModel != "" || len(st.Models) != 0 || len(st.Attachments) != 0 {
		t.Fatalf("account change retained previous account metadata: %#v", st)
	}
}

func TestMultiInstanceRegistryAndPartialShutdown(t *testing.T) {
	dir := t.TempDir()
	statePath := filepath.Join(dir, "host-state.json")
	instancesDir := filepath.Join(dir, "instances")
	if err := SaveHostState(statePath, HostState{PID: 0, Port: 0, ProfileDir: dir}); err != nil {
		t.Fatal(err)
	}

	alive := map[int]bool{101: true, 202: true}
	isAlive := func(pid int) bool { return alive[pid] }

	mgr1 := &Manager{statePath: statePath, instancesDir: instancesDir, selfPID: 101, isAliveFn: isAlive}
	mgr2 := &Manager{statePath: statePath, instancesDir: instancesDir, selfPID: 202, isAliveFn: isAlive}
	stale := &Manager{statePath: statePath, instancesDir: instancesDir, selfPID: 999, isAliveFn: isAlive}

	if err := mgr1.RegisterInstance("target-1"); err != nil {
		t.Fatal(err)
	}
	if err := stale.RegisterInstance("target-stale"); err != nil {
		t.Fatal(err)
	}
	if err := mgr2.RegisterInstance("target-2"); err != nil {
		t.Fatal(err)
	}

	claimedByOthers := mgr2.ClaimedTargetIDs()
	if !claimedByOthers["target-1"] || claimedByOthers["target-2"] || claimedByOthers["target-stale"] {
		t.Fatalf("unexpected claimed targets for mgr2: %#v", claimedByOthers)
	}

	var closedTarget, closedBrowser bool
	if err := mgr2.CloseHost(context.Background(),
		func(_ context.Context) error { closedTarget = true; return nil },
		func(_ context.Context) error { closedBrowser = true; return nil },
	); err != nil {
		t.Fatal(err)
	}
	if !closedTarget || closedBrowser {
		t.Fatalf("expected only target close while sibling alive (closedTarget=%v closedBrowser=%v)", closedTarget, closedBrowser)
	}
	if _, err := LoadHostState(statePath); err != nil {
		t.Fatalf("expected host-state.json preserved while sibling alive: %v", err)
	}

	alive[202] = false
	closedTarget, closedBrowser = false, false
	if err := mgr1.CloseHost(context.Background(),
		func(_ context.Context) error { closedTarget = true; return nil },
		func(_ context.Context) error { closedBrowser = true; return nil },
	); err != nil {
		t.Fatal(err)
	}
	if closedTarget || !closedBrowser {
		t.Fatalf("expected full browser close when last instance exits (closedTarget=%v closedBrowser=%v)", closedTarget, closedBrowser)
	}
	if _, err := LoadHostState(statePath); err == nil {
		t.Fatal("expected host-state.json removed when last instance exits")
	}
}

func TestProfilePathsAndSwitchProfileIsolation(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())

	defDir, defState, err := ProfilePaths("default")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(defDir, filepath.Join("WebEgg", "gemini-cdp-profile")) || !strings.HasSuffix(defState, filepath.Join("WebEgg", "host-state.json")) {
		t.Fatalf("unexpected default profile paths: dir=%q state=%q", defDir, defState)
	}

	pDir, pState, err := ProfilePaths("acc_demo")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(pDir, filepath.Join("profiles", "acc_demo")) || !strings.Contains(pState, filepath.Join("profiles", "acc_demo-state.json")) {
		t.Fatalf("unexpected secondary profile paths: dir=%q state=%q", pDir, pState)
	}
	if _, _, err := ProfilePaths("../escape"); err == nil {
		t.Fatal("expected path traversal profile ID to be rejected")
	}

	mgr, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	mgr.SetMetadata("first@example.com", "Neon 高", []ModelOption{{Name: "Neon 高", Selected: true}, {Name: "4 Carbon", Disabled: true, DisabledReason: "已达额度上限"}})
	if stBefore := mgr.Status(); len(stBefore.Models) != 2 || !stBefore.Models[1].Disabled || stBefore.Models[1].DisabledReason != "已达额度上限" {
		t.Fatalf("expected disabled model metadata preserved, got %#v", stBefore.Models)
	}
	mgr.SetThinking("高", []ModelOption{{Name: "低"}, {Name: "高", Selected: true}})
	mgr.SetQuota(QuotaInfo{Plan: "Google AI Pro", Status: "ok"})
	mgr.SwitchProfilePaths("acc_demo", pDir, pState)

	st := mgr.Status()
	if st.ProfileID != "acc_demo" || st.ProfileDir != pDir || st.AccountEmail != "" || len(st.Models) != 0 || st.CurrentThinkingLevel != "" || len(st.ThinkingLevels) != 0 || st.Quota.Plan != "" {
		t.Fatalf("expected isolated clean status after SwitchProfilePaths, got %#v", st)
	}
}

func TestQuotaUsagePagePreservedAndModelNormalized(t *testing.T) {
	mgr, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	mgr.SetQuota(QuotaInfo{
		Plan:           "Google AI Pro",
		Status:         "ok",
		CurrentPercent: 18,
		HasCurrent:     true,
		CurrentResetAt: "重置时间：18:00",
		WeeklyPercent:  42,
		HasWeekly:      true,
		WeeklyResetAt:  "重置时间：下周一",
		ExtraUsage:     "已关闭",
		Source:         "usage_page",
	})
	mgr.SetQuota(QuotaInfo{
		Plan:   "Gemini 标准版",
		Status: "ok",
		Source: "dom",
	})
	q := mgr.Status().Quota
	if q.Plan != "Google AI Pro" || q.CurrentPercent != 18 || q.WeeklyPercent != 42 || q.Source != "usage_page" {
		t.Fatalf("expected usage_page quota preserved over passive dom update, got %#v", q)
	}

	mgr.SetMetadata("u@example.com", "Neon 高", []ModelOption{
		{Name: "4 Hydrogen", Description: "日常帮助"},
		{Name: "4 Neon", Description: "更深入的分析", Selected: true},
	})
	if got := mgr.Status().CurrentModel; got != "4 Neon" {
		t.Fatalf("expected CurrentModel normalized to %q, got %q", "4 Neon", got)
	}
}

func TestBuildLaunchArgsHiddenAndVisibilityState(t *testing.T) {
	profileDir := `C:\Users\demo\AppData\Local\WebEgg\gemini-cdp-profile`
	hiddenArgs := BuildLaunchArgsWithOptions(profileDir, 9222, true)
	if !containsArg(hiddenArgs, "--window-position=-32000,-32000") {
		t.Fatalf("expected off-screen launch position when startHidden=true, got %v", hiddenArgs)
	}
	shownArgs := BuildLaunchArgsWithOptions(profileDir, 9222, false)
	if containsArg(shownArgs, "--window-position=-32000,-32000") {
		t.Fatalf("did not expect off-screen launch position when startHidden=false, got %v", shownArgs)
	}

	mgr, err := NewManager()
	if err != nil {
		t.Fatal(err)
	}
	if !mgr.StartHidden() {
		t.Fatal("expected Manager StartHidden default true")
	}
	mgr.SetStartHidden(false)
	if mgr.StartHidden() {
		t.Fatal("expected StartHidden=false after update")
	}
	mgr.SetUserVisible(true)
	if !mgr.UserVisible() {
		t.Fatal("expected UserVisible=true")
	}
	mgr.SwitchProfilePaths("acc_next", profileDir, filepath.Join(filepath.Dir(profileDir), "next-state.json"))
	if mgr.UserVisible() {
		t.Fatal("expected UserVisible reset to false on SwitchProfilePaths")
	}
}

func containsArg(args []string, target string) bool {
	for _, arg := range args {
		if arg == target {
			return true
		}
	}
	return false
}
