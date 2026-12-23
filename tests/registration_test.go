package tests

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Regression tests for the two lifecycle registration failures reported
// against UltraLite:
//
//	"no origin remote; register a local:<uuid> project explicitly"
//	"project not registered; the start event registers it"
//
// They run the installed Claude Code hook commands through the shell, exactly
// as the client does.

func bareRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"config", "user.email", "t@example.invalid"}, {"config", "user.name", "Tester"}} {
		if out, e := exec.Command("git", append([]string{"-C", repo}, args...)...).CombinedOutput(); e != nil {
			t.Fatal(string(out))
		}
	}
	commit(t, repo, "a.txt", "a")
	return repo
}

func hookedFixture(t *testing.T, repo string) (fixture, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("hook command strings use POSIX sh")
	}
	f := fixture{t: t, home: filepath.Join(t.TempDir(), "memory"), repo: repo}
	if out, e := f.ul("", nil, "init"); e != nil {
		t.Fatal(out)
	}
	if out, e := f.ul("", nil, "hooks", "claude", "--dir", repo, "--yes"); e != nil {
		t.Fatal(out)
	}
	return f, filepath.Join(repo, ".claude", "settings.json")
}

func TestLocalCheckoutWithoutOriginIsCapturedAfterInitLocal(t *testing.T) {
	f, hooks := hookedFixture(t, bareRepo(t))
	out, e := f.hook(hooks, "SessionStart", `{}`)
	if e == nil || !strings.Contains(out, "projects init-local") {
		t.Fatalf("missing-origin checkout must fail with a fix, got %v: %s", e, out)
	}
	if n := f.sql("SELECT COUNT(*) FROM projects"); n != 0 {
		t.Fatal("a project was invented for an unidentified checkout")
	}
	out, e = f.ul("", nil, "projects", "init-local", "--dir", f.repo, "--name", "Local only")
	if e != nil || !strings.Contains(out, "bound to local:") {
		t.Fatal(out, e)
	}
	again, e := f.ul("", nil, "projects", "init-local", "--dir", f.repo)
	if e != nil || f.sql("SELECT COUNT(*) FROM projects") != 1 {
		t.Fatal("init-local is not idempotent", again, e)
	}
	if out, e = f.hook(hooks, "SessionStart", `{}`); e != nil || !strings.Contains(out, "UNTRUSTED DATA") {
		t.Fatal("start after init-local:", out, e)
	}
	if out, e = f.hook(hooks, "SessionEnd", `{}`); e != nil {
		t.Fatal(out, e)
	}
	if f.sql("SELECT COUNT(*) FROM sessions WHERE agent_id='claude'") != 1 {
		t.Fatal("session not recorded for the local project")
	}
	if f.sql("SELECT COUNT(*) FROM sessions WHERE finished_at IS NOT NULL") != 0 {
		t.Fatal("a lifecycle end event was turned into a finished session")
	}
}

func TestNonStartEventRegistersProjectWithoutClaimingCompletion(t *testing.T) {
	f, hooks := hookedFixture(t, gitFixture(t))
	// The project was never registered (no start event): previously
	// "project not registered; the start event registers it".
	out, e := f.hook(hooks, "SessionEnd", `{}`)
	if e != nil {
		t.Fatal("end event before any start failed:", out)
	}
	if f.sql("SELECT COUNT(*) FROM projects WHERE repository='github.com/example-owner/demo-app'") != 1 {
		t.Fatal("project not registered from its canonical remote")
	}
	if f.sql("SELECT COUNT(*) FROM events WHERE body LIKE '%Client session ended%'") != 1 || f.sql("SELECT COUNT(*) FROM sessions") != 0 {
		t.Fatal("end event must be recorded as metadata only, with no invented session")
	}
	if out, e = f.hook(hooks, "Stop", `{}`); e != nil {
		t.Fatal(out)
	}
	if f.sql("SELECT COUNT(*) FROM projects") != 1 {
		t.Fatal("a second event duplicated the project")
	}
}

func TestRemoteAddedLaterNeedsExplicitLink(t *testing.T) {
	repo := bareRepo(t)
	f, hooks := hookedFixture(t, repo)
	if out, e := f.ul("", nil, "projects", "init-local", "--dir", repo); e != nil {
		t.Fatal(out)
	}
	if out, e := f.hook(hooks, "SessionStart", `{}`); e != nil {
		t.Fatal(out)
	}
	project := firstProject(t, f)
	if out, e := exec.Command("git", "-C", repo, "remote", "add", "origin", "https://github.com/Example-Owner/Later.git").CombinedOutput(); e != nil {
		t.Fatal(string(out))
	}
	out, e := f.hook(hooks, "PreCompact", `{}`)
	if e != nil || !strings.Contains(out, "thoth-lite projects link "+project+" github.com/example-owner/later") {
		t.Fatalf("unlinked new remote must keep the binding and say how to link, got %v: %s", e, out)
	}
	if f.sql("SELECT COUNT(*) FROM projects") != 1 {
		t.Fatal("a new remote silently created a second project")
	}
	if out, e = f.ul("", nil, "projects", "link", project, "https://github.com/Example-Owner/Later.git", "--yes"); e != nil {
		t.Fatal(out)
	}
	if out, e = f.hook(hooks, "PreCompact", `{}`); e != nil || strings.Contains(out, "not linked") {
		t.Fatal("linked remote still reported as unlinked:", out, e)
	}
	if f.sql("SELECT COUNT(*) FROM projects") != 1 || f.sql("SELECT COUNT(*) FROM project_aliases") != 1 {
		t.Fatal("link did not resolve to the existing project")
	}
}

func firstProject(t *testing.T, f fixture) string {
	t.Helper()
	out, e := f.ul("", nil, "projects")
	if e != nil {
		t.Fatal(out)
	}
	return strings.Fields(out)[0]
}

var hookEvents = []string{"SessionStart", "UserPromptSubmit", "PreCompact", "Stop", "SessionEnd"}

// Hooks installed at user scope also run where there is no project: a plain
// folder or a repository without a commit. They must stay quiet there.
func TestHooksAreQuietWithoutACheckout(t *testing.T) {
	empty := t.TempDir()
	if out, e := exec.Command("git", "-C", empty, "init", "-q").CombinedOutput(); e != nil {
		t.Fatal(string(out))
	}
	for name, dir := range map[string]string{"plain folder": t.TempDir(), "no commit": empty} {
		f, hooks := hookedFixture(t, dir)
		for _, event := range hookEvents {
			// Claude Code names the folder its session started in.
			if out, e := f.hook(hooks, event, `{"session_id":"s1"}`, "CLAUDE_PROJECT_DIR="+dir); e != nil || out != "" {
				t.Errorf("%s: %s must do nothing, got %v: %s", name, event, e, out)
			}
		}
		if n := f.sql("SELECT (SELECT COUNT(*) FROM projects)+(SELECT COUNT(*) FROM sessions)+(SELECT COUNT(*) FROM events)"); n != 0 {
			t.Errorf("%s: %d rows recorded without a project", name, n)
		}
	}
}

// A session that started in a checkout is still recorded while the agent works
// in a folder outside Git; one that started outside Git never picks up the
// project of a checkout it visits.
func TestHooksFollowTheSessionOutOfACheckout(t *testing.T) {
	f, hooks := hookedFixture(t, gitFixture(t))
	plain, repo := t.TempDir(), f.repo
	if out, e := f.hook(hooks, "SessionStart", `{"session_id":"s1"}`, "CLAUDE_PROJECT_DIR="+repo); e != nil {
		t.Fatal(out)
	}
	f.repo = plain
	if out, e := f.hook(hooks, "PreCompact", `{"session_id":"s1"}`, "CLAUDE_PROJECT_DIR="+repo); e != nil {
		t.Fatal(out)
	}
	if f.sql("SELECT COUNT(*) FROM records WHERE body LIKE 'Client is about to compact%'") != 1 {
		t.Fatal("the session's checkpoint was lost outside its checkout")
	}
	f.repo = repo
	if out, e := f.hook(hooks, "SessionStart", `{"session_id":"s2"}`, "CLAUDE_PROJECT_DIR="+plain); e != nil || out != "" {
		t.Fatalf("a session from outside Git: %v: %s", e, out)
	}
	if n := f.sql("SELECT COUNT(*) FROM sessions"); n != 1 {
		t.Fatal("sessions", n)
	}
}

// Quiet is only for "no checkout": a checkout Git cannot read is an error.
func TestHooksReportAGitFailure(t *testing.T) {
	f, hooks := hookedFixture(t, gitFixture(t))
	if e := os.WriteFile(filepath.Join(f.repo, ".git", "config"), []byte("damaged\n["), 0600); e != nil {
		t.Fatal(e)
	}
	out, e := f.hook(hooks, "SessionStart", `{}`)
	if e == nil || !strings.Contains(out, "git cannot read this checkout: fatal: bad config") {
		t.Fatalf("an unreadable checkout was ignored: %v: %s", e, out)
	}
}

// Rerunning the installer adds nothing, also when the user guarded the hooks.
func TestHooksInstallIsIdempotentBehindAGuard(t *testing.T) {
	f, hooks := hookedFixture(t, gitFixture(t))
	b, e := os.ReadFile(hooks)
	if e != nil {
		t.Fatal(e)
	}
	const start = `"command": "'`
	if n := strings.Count(string(b), start); n != len(hookEvents) {
		t.Fatalf("%d hook commands", n)
	}
	guarded := strings.ReplaceAll(string(b), start, `"command": "git rev-parse --verify -q HEAD || exit 0; '`)
	if e = os.WriteFile(hooks, []byte(guarded), 0600); e != nil {
		t.Fatal(e)
	}
	if out, e := f.ul("", nil, "hooks", "claude", "--dir", f.repo, "--yes"); e != nil {
		t.Fatal(out)
	}
	after, _ := os.ReadFile(hooks)
	if n := strings.Count(string(after), " lifecycle claude "); n != len(hookEvents) {
		t.Fatalf("%d hooks after reinstalling, want %d", n, len(hookEvents))
	}
}
