// Command thoth-lite is ThothMemory Lite: shared agent memory
// in one native executable and one SQLite file. No Docker, no database
// server, no web server: agents launch it over MCP stdio; owners use the CLI.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/capture"
	"github.com/Lord1Egypt/ThothMemory-Lite/internal/cli"
	"github.com/Lord1Egypt/ThothMemory-Lite/internal/lite"
	"github.com/Lord1Egypt/ThothMemory-Lite/internal/memory"
	"github.com/Lord1Egypt/ThothMemory-Lite/internal/sqlite"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const usage = `ThothMemory Lite %s (SQLite; headless: no server, no web UI)

  init                          create the data directory, credentials and database
  connect CLIENT|all [--scope project|user] [--dir PATH] [--yes] [--dry-run]
                                register thoth-lite with claude, codex, opencode, antigravity,
                                cline, roo, cursor, continue or commandcode (all = every
                                detected client);
                                shows each file first and backs up anything it changes
  disconnect CLIENT|all [...]   remove only the thoth-lite entries
  integrations list|capabilities|doctor [CLIENT] [--scope S] [--dir PATH]
                                detected clients, what Lite implements for each, and
                                real verification (client CLI checks, observed sessions)
  doctor                        verify files, permissions, integrity and a real MCP session
  mcp-stdio --token-file FILE [--bind auto|cwd|none] [--project-dir DIR]
                                serve one client over stdin/stdout (clients launch this). The
                                agent is bound to the project of the checkout it starts in
  status                        storage usage and counts

Inspect memory (read-only, as the local owner):
  projects                      every project: activity, blockers, next action
  projects link PROJECT IDENTITY [--yes]
                                make another identity (e.g. a newly added Git remote) resolve
                                to PROJECT; refuses identities owned by another project
  projects unlink PROJECT IDENTITY [--yes]
  projects aliases PROJECT      identities linked to PROJECT
  projects init-local [--dir PATH] [--name NAME]
                                give a checkout without an origin remote a stable
                                local:<uuid> identity (stored in its .git/config)
  brief PROJECT [--head SHA]    resume briefing; --head marks stale evidence
  search PROJECT QUERY          search records, tasks, events and evidence
  tasks PROJECT [--state S]     tasks, optionally by state
  timeline PROJECT              recent activity
  call TOOL [JSON]              any read tool by MCP name, e.g. call get_task '{"project_id":"…","task_id":"…"}'

Manage memory:
  backup [FILE]                 consistent online snapshot with SHA-256 sidecar
  restore FILE [--confirm]      verify only; with --confirm, also replace the
                                memory (the previous file is kept)
  import-ultralite [--from DIR | --file DB]
                                copy ThothMemory UltraLite memory into a new Lite data
                                directory; the UltraLite files are only read
  export PROJECT [--format 1] > FILE
                                portable project export; format 1 is readable by UltraLite and
                                Lite before 0.2.0, without checkpoint fields, relations and tags
  import < FILE                 fast-forward import; never overwrites newer state
  attest PROJECT EVIDENCE OPERATION STATEMENT   owner review of reported evidence
  pin PROJECT RECORD            show a record at the top of every briefing (at most 10);
                                unpin PROJECT RECORD takes it off
  metrics on|off|show|reset     optional local counters of tool calls: how many, how
                                long, how many bytes. Off by default, never sent anywhere
  permissions PRINCIPAL ...     narrow, read-only or revoke a client credential
  instructions [--dir PATH]     add the shared memory protocol to AGENTS.md/CLAUDE.md
  hooks codex|claude|opencode [--scope project|user] [--dir PATH] [--yes]
                                install lifecycle hooks: session-start context, session
                                resume, compaction checkpoints, optional prompt capture
  capture status|set MODE|pending|retry
                                MODE is off, metadata (default) or prompts (opt-in)

Data directory: %s (override with --data DIR or THOTH_LITE_HOME)
`

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	if e := run(ctx, os.Args[1:]); e != nil {
		slog.Error("operation failed", "error", memory.SafeError(e))
		os.Exit(1)
	}
}

func interactive(f *os.File) bool {
	st, e := f.Stat()
	return e == nil && st.Mode()&os.ModeCharDevice != 0
}

// flag removes "--name VALUE" from args and returns VALUE.
func flag(args []string, name string) (string, []string) {
	for i := 0; i < len(args)-1; i++ {
		if args[i] == name {
			return args[i+1], append(append([]string{}, args[:i]...), args[i+2:]...)
		}
	}
	return "", args
}

func run(ctx context.Context, args []string) error {
	dir, args := flag(args, "--data")
	if dir == "" {
		d, e := lite.DefaultDir()
		if e != nil {
			return e
		}
		dir = d
	}
	dir, _ = filepath.Abs(dir)
	h := lite.Home{Dir: dir}
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Printf(usage, memory.LiteVersion, dir)
		return nil
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "version":
		fmt.Println(memory.LiteVersion)
		return nil
	case "init":
		if e := lite.Init(ctx, h); e != nil {
			return e
		}
		fmt.Printf("ThothMemory Lite memory ready in %s\nNext: thoth-lite connect all   (then restart your agents)\n", dir)
		return nil
	case "mcp-stdio":
		token, rest := flag(rest, "--token-file")
		mode, rest := flag(rest, "--bind")
		project, rest := flag(rest, "--project-dir")
		if token == "" || len(rest) != 0 {
			return errors.New("mcp-stdio --token-file FILE [--bind auto|cwd|none] [--project-dir DIR]")
		}
		// stdout carries the protocol; diagnostics go to stderr only.
		return lite.Stdio(ctx, h, token, lite.Binding{Mode: mode, Dir: project})
	case "projects":
		if len(rest) > 0 {
			return projectIdentities(ctx, h, rest)
		}
		return inspect(ctx, h, cmd, rest)
	case "brief", "search", "tasks", "timeline", "call":
		return inspect(ctx, h, cmd, rest)
	case "status":
		st, e := lite.Status(ctx, h)
		if e != nil {
			return e
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(st)
	case "doctor":
		return doctor(ctx, h)
	case "backup":
		target := ""
		if len(rest) == 1 {
			target = rest[0]
		}
		path, sum, e := lite.Backup(ctx, h, target)
		if e == nil {
			fmt.Printf("Backup verified: %s\nsha256=%s\n", path, sum)
		}
		return e
	case "restore":
		confirmed := len(rest) == 2 && rest[1] == "--confirm"
		// Verifying alone succeeds, so a mistyped --confirm must not pass for it.
		if len(rest) != 1 && !confirmed {
			return errors.New("restore FILE [--confirm]")
		}
		kept, e := lite.Restore(ctx, h, rest[0], confirmed)
		if e != nil {
			return e
		}
		if !confirmed {
			fmt.Println("Backup verified; nothing was changed. To replace the current memory (it is kept as a .before-restore copy), rerun with --confirm.")
			return nil
		}
		if kept != "" {
			fmt.Printf("Restored. Previous memory kept at: %s\n", kept)
		} else {
			fmt.Println("Restored into a new data directory.")
		}
		fmt.Println("Next: thoth-lite init (creates this machine's credentials), then thoth-lite connect all.")
		return nil
	case "import-ultralite":
		from, rest := flag(rest, "--from")
		file, rest := flag(rest, "--file")
		if len(rest) != 0 || (from != "" && file != "") {
			return errors.New("import-ultralite [--from DIR | --file DB]")
		}
		if file == "" {
			if from == "" {
				d, e := lite.UltraLiteDefaultDir()
				if e != nil {
					return e
				}
				from = d
			}
			file = filepath.Join(from, "memory.db")
		}
		file, _ = filepath.Abs(file)
		if file == h.DB() {
			return errors.New("source and target are the same database")
		}
		r, e := lite.ImportUltraLite(ctx, h, file)
		if e != nil {
			return e
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		if e = enc.Encode(r); e != nil {
			return e
		}
		fmt.Println("Imported. UltraLite was not modified. Lite has new credentials: run thoth-lite connect.")
		return nil
	case "export", "import", "attest":
		s, release, e := lite.Open(ctx, h)
		if e != nil {
			return e
		}
		defer release()
		if cmd != "attest" {
			return cli.Portable(ctx, s, cmd, rest)
		}
		if len(rest) != 4 {
			return errors.New("attest PROJECT_ID EVIDENCE_ID OPERATION_ID STATEMENT")
		}
		p := memory.Principal{ID: "local-owner", Owner: true, Write: true, Projects: []string{"*"}}
		if e = s.Register(ctx, p); e != nil {
			return e
		}
		v, e := s.Call(ctx, p, "attest_evidence", memory.Input{ProjectID: rest[0], EvidenceID: rest[1], OperationID: rest[2], Body: rest[3]})
		if e != nil {
			return e
		}
		return json.NewEncoder(os.Stdout).Encode(v)
	case "pin", "unpin":
		if len(rest) != 2 || !memory.UUID(rest[0]) || !memory.UUID(rest[1]) {
			return errors.New("usage: " + cmd + " PROJECT_ID RECORD_ID")
		}
		s, release, e := lite.Open(ctx, h)
		if e != nil {
			return e
		}
		defer release()
		if e = s.Pin(ctx, strings.ToLower(rest[0]), strings.ToLower(rest[1]), cmd == "pin"); e != nil {
			return e
		}
		fmt.Println("Done. Agents see this in their next briefing.")
		return nil
	case "metrics":
		return metrics(ctx, h, rest)
	case "connect", "disconnect":
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		envFor := func(d string) cli.Env { return cli.DefaultEnv(d, cli.LaunchFor(exe, dir, h.Secrets())) }
		o, env, e := cli.ParseClientArgs(ctx, rest, envFor)
		if e != nil {
			return e
		}
		if cmd == "disconnect" {
			return cli.Disconnect(ctx, o, env)
		}
		if _, e = os.Stat(h.DB()); e != nil {
			return errors.New("no memory yet; run: thoth-lite init")
		}
		return cli.Connect(ctx, o, env, func(client string) error { return cli.EnsureCredential(h.Secrets(), client) })
	case "integrations":
		exe, e := os.Executable()
		if e != nil {
			return e
		}
		envFor := func(d string) cli.Env { return cli.DefaultEnv(d, cli.LaunchFor(exe, dir, h.Secrets())) }
		return cli.Integrations(ctx, rest, envFor, func(ctx context.Context) ([]memory.Row, error) {
			s, release, e := lite.Open(ctx, h)
			if e != nil {
				return nil, e
			}
			defer release()
			return s.Integrations(ctx)
		})
	case "lifecycle":
		if len(rest) < 2 {
			return errors.New("lifecycle AGENT start|prompt|checkpoint|compacted|idle|error|end --token-file FILE [--native-session ID]")
		}
		token, more := flag(rest[2:], "--token-file")
		native, _ := flag(more, "--native-session")
		if token == "" {
			token = filepath.Join(h.Secrets(), rest[0]+"_token")
		}
		return lite.Lifecycle(ctx, h, rest[0], rest[1], token, native)
	case "hooks":
		agent := ""
		if len(rest) > 0 {
			agent = rest[0]
		}
		return cli.HooksWith(ctx, rest, []string{"--data", dir, "--token-file", filepath.Join(h.Secrets(), agent+"_token")}, func(ctx context.Context) error { return doctor(ctx, h) })
	case "capture":
		return cli.CaptureCommand(h.CaptureDir(), rest, func(client string) (capture.Caller, func(), error) {
			if _, e := cli.AdapterFor(client); e != nil {
				return nil, nil, e
			}
			return h.Caller(ctx, filepath.Join(h.Secrets(), client+"_token"))
		})
	case "permissions":
		// The policy lives in DIR/.secrets; each new mcp-stdio session reads it.
		if e := os.Chdir(dir); e != nil {
			return e
		}
		return cli.Permissions(rest)
	case "instructions":
		return cli.Instructions(rest)
	}
	return fmt.Errorf("unknown command %q; run help", cmd)
}

// doctor checks files, integrity and a genuine stdio MCP session through a
// child process, then confirms the child exited when the session closed.
func doctor(ctx context.Context, h lite.Home) error {
	fail := 0
	report := func(ok bool, what string, detail any) {
		mark := "OK  "
		if !ok {
			mark, fail = "FAIL", fail+1
		}
		fmt.Printf("%s %s %v\n", mark, what, detail)
	}
	for _, p := range []struct {
		path string
		mode os.FileMode
	}{{h.Dir, 0700}, {h.Secrets(), 0700}, {h.DB(), 0600}} {
		st, e := os.Stat(p.path)
		switch {
		case e != nil:
			report(false, "exists", p.path)
		case runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0:
			report(false, "owner-only permissions", fmt.Sprintf("%s is %v", p.path, st.Mode().Perm()))
		default:
			report(true, "owner-only", p.path)
		}
	}
	if fail > 0 {
		return errors.New("run: thoth-lite init")
	}
	st, e := lite.Status(ctx, h)
	if e != nil {
		report(false, "database", memory.SafeError(e))
		return errors.New("doctor found problems")
	}
	report(true, "database", fmt.Sprintf("%v, schema %v, %v bytes", st["engine"], st["schema"], st["database_bytes"]))
	s, err := sqlite.Open(ctx, h.DB())
	if err == nil {
		err = sqlite.Check(ctx, s.DB)
		s.Close()
	}
	report(err == nil, "integrity and foreign keys", memory.SafeError(errOrNil(err)))
	exe, _ := os.Executable()
	child := exec.Command(exe, "--data", h.Dir, "mcp-stdio", "--token-file", filepath.Join(h.Secrets(), "read_token"))
	cctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	start := time.Now()
	cs, e := mcp.NewClient(&mcp.Implementation{Name: "thoth-lite-doctor", Version: memory.LiteVersion}, nil).Connect(cctx, &mcp.CommandTransport{Command: child}, nil)
	if e != nil {
		report(false, "MCP stdio handshake", e)
		return errors.New("doctor found problems")
	}
	tools, e := cs.ListTools(cctx, nil)
	if e == nil {
		_, e = cs.CallTool(cctx, &mcp.CallToolParams{Name: "memory_get_health", Arguments: map[string]any{}})
	}
	elapsed := time.Since(start)
	_ = cs.Close()
	report(e == nil, "MCP stdio session (read credential)", fmt.Sprintf("%d tools, handshake+health %v", len(tools.Tools), elapsed.Round(time.Millisecond)))
	exited := child.ProcessState != nil && child.ProcessState.Exited()
	report(exited, "stdio process exited after the session", fmt.Sprint(exited))
	if fail > 0 {
		return errors.New("doctor found problems")
	}
	fmt.Println("ThothMemory Lite is healthy.")
	return nil
}

func errOrNil(e error) error {
	if e == nil {
		return errors.New("ok")
	}
	return e
}

func metrics(ctx context.Context, h lite.Home, args []string) error {
	s, release, e := lite.Open(ctx, h)
	if e != nil {
		return e
	}
	defer release()
	switch first(args) {
	case "on", "off":
		if e = h.SetMetrics(args[0] == "on"); e != nil {
			return e
		}
		fmt.Println("Metrics are " + args[0] + " for agents that start from now on. They stay in this database.")
		return nil
	case "reset":
		if e = s.ResetMetrics(ctx); e != nil {
			return e
		}
		fmt.Println("Metrics deleted.")
		return nil
	case "", "show":
	default:
		return errors.New("usage: metrics on|off|show|reset")
	}
	rows, e := s.Metrics(ctx, time.Now().UTC().AddDate(0, 0, -29).Format("2006-01-02"))
	if e != nil {
		return e
	}
	state := "off"
	if h.MetricsOn() {
		state = "on"
	}
	fmt.Printf("Metrics are %s. Calls of the last 30 days; running agents add theirs every few minutes.\n", state)
	if len(rows) == 0 {
		return nil
	}
	fmt.Printf("%-22s %8s %8s %7s %9s %10s %11s %8s %7s\n", "tool", "calls", "refused", "failed", "results", "bytes", "omitted", "avg ms", "<=20ms")
	for _, r := range rows {
		n := func(k string) float64 { v, _ := r[k].(float64); return v }
		fmt.Printf("%-22s %8.0f %8.0f %7.0f %9.0f %10.0f %11.0f %8.1f %6.0f%%\n", r["tool"], n("calls"), n("refused"), n("failed"), n("results"), n("bytes"), n("omitted_bytes"), n("microseconds")/n("calls")/1000, 100*n("le_20")/n("calls"))
	}
	fmt.Println("omitted = bytes left out of briefings by shortening or max_bytes. A token is several bytes; how many depends on the model.")
	return nil
}

// inspect runs read tools as the local owner through the same validated path
// MCP clients use. Stored content is printed as data, never interpreted.
func inspect(ctx context.Context, h lite.Home, cmd string, args []string) error {
	head, args := flag(args, "--head")
	state, args := flag(args, "--state")
	tool, in := "", map[string]any{}
	need := func(n int, form string) error {
		if len(args) != n {
			return errors.New("usage: " + cmd + " " + form)
		}
		return nil
	}
	switch cmd {
	case "projects":
		tool = "list_projects"
		if e := need(0, ""); e != nil {
			return e
		}
	case "brief":
		tool, in["project_id"] = "get_project_context", first(args)
		if head != "" {
			in["git_revision"] = head
		}
		if e := need(1, "PROJECT [--head SHA]"); e != nil {
			return e
		}
	case "search":
		if e := need(2, "PROJECT QUERY"); e != nil {
			return e
		}
		tool, in["project_id"], in["query"] = "search", args[0], args[1]
	case "tasks":
		tool, in["project_id"] = "list_tasks", first(args)
		if state != "" {
			in["state"] = state
		}
		if e := need(1, "PROJECT [--state STATE]"); e != nil {
			return e
		}
	case "timeline":
		tool, in["project_id"], in["limit"] = "get_recent_activity", first(args), 50
		if e := need(1, "PROJECT"); e != nil {
			return e
		}
	case "call":
		if len(args) < 1 || len(args) > 2 {
			return errors.New("usage: call TOOL [JSON]")
		}
		tool = args[0]
		if len(args) == 2 {
			if e := json.Unmarshal([]byte(args[1]), &in); e != nil {
				return errors.New("arguments must be a JSON object")
			}
		}
	}
	if memory.IsWrite(tool) {
		return errors.New("inspection is read-only; agents write through MCP")
	}
	s, release, e := lite.Open(ctx, h)
	if e != nil {
		return e
	}
	defer release()
	if cmd == "projects" {
		rows, e := memory.Call(ctx, s, lite.Owner, "overview", memory.Input{})
		if e != nil {
			return e
		}
		list := rows.([]memory.Row)
		if len(list) == 0 {
			fmt.Println("No projects yet. Agents register one with memory_create_project.")
		}
		for _, r := range list {
			last := "no activity"
			if v, ok := r["last_activity_at"].(string); ok {
				last = "active " + v
			}
			fmt.Printf("%s  %s\n  %s  (%s)\n  next: %s\n\n", r["id"], r["name"], r["repository"], last, r["next_recommended_action"])
		}
		return nil
	}
	b, _ := json.Marshal(in)
	v, e := lite.Call(ctx, s, lite.Owner, tool, b)
	if e != nil {
		return e
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	return enc.Encode(map[string]any{"data": v})
}

func first(args []string) string {
	if len(args) > 0 {
		return args[0]
	}
	return ""
}

// projectIdentities implements the owner-only identity commands.
func projectIdentities(ctx context.Context, h lite.Home, args []string) error {
	yes := false
	var rest []string
	for _, a := range args {
		if a == "--yes" {
			yes = true
		} else {
			rest = append(rest, a)
		}
	}
	s, release, e := lite.Open(ctx, h)
	if e != nil {
		return e
	}
	defer release()
	switch {
	case len(rest) >= 1 && rest[0] == "init-local":
		return initLocal(ctx, s, rest[1:])
	case len(rest) == 2 && rest[0] == "aliases":
		rows, e := s.Aliases(ctx, rest[1])
		if e != nil {
			return e
		}
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{"data": rows})
	case len(rest) == 3 && (rest[0] == "link" || rest[0] == "unlink"):
		identity, e := memory.CanonicalRepository(rest[2])
		if e != nil {
			return e
		}
		if !memory.UUID(rest[1]) {
			return errors.New("PROJECT must be a project ID (see: thoth-lite projects)")
		}
		verb := map[string]string{"link": "resolve to", "unlink": "stop resolving to"}[rest[0]]
		fmt.Printf("%s will %s project %s.\n", identity, verb, rest[1])
		if !yes {
			if !interactive(os.Stdin) {
				return errors.New("confirmation required: rerun with --yes")
			}
			fmt.Print("Proceed? [y/N] ")
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if strings.ToLower(strings.TrimSpace(line)) != "y" {
				return errors.New("cancelled; nothing changed")
			}
		}
		if rest[0] == "link" {
			e = s.LinkIdentity(ctx, rest[1], identity, lite.Owner)
		} else {
			e = s.UnlinkIdentity(ctx, rest[1], identity, lite.Owner)
		}
		if e == nil {
			fmt.Println("Done. The change is recorded in the project's history.")
		}
		return e
	}
	return errors.New("projects [link|unlink PROJECT IDENTITY [--yes] | aliases PROJECT]")
}

// initLocal binds a checkout without an origin remote to a local:<uuid>
// project. The binding lives in that checkout's .git/config (never committed);
// running it again reuses the existing binding.
func initLocal(ctx context.Context, s *sqlite.Store, args []string) error {
	dir, args := flag(args, "--dir")
	name, args := flag(args, "--name")
	if len(args) != 0 {
		return errors.New("projects init-local [--dir PATH] [--name NAME]")
	}
	if dir == "" {
		dir = "."
	}
	git := func(a ...string) (string, error) {
		out, e := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, a...)...).Output()
		return strings.TrimSpace(string(out)), e
	}
	top, e := git("rev-parse", "--show-toplevel")
	if e != nil {
		return errors.New("not a Git checkout: " + dir)
	}
	if remote, e := git("remote", "get-url", "origin"); e == nil && remote != "" {
		return fmt.Errorf("this checkout has an origin remote (%s); agents use it as the identity, no local binding is needed", remote)
	}
	identity, _ := git("config", "--get", capture.BindingKey)
	if identity == "" {
		identity = "local:" + memory.NewID()
		if _, e = git("config", "--local", capture.BindingKey, identity); e != nil {
			return errors.New("could not write the binding to .git/config")
		}
	} else if identity, e = memory.CanonicalRepository(identity); e != nil {
		return e
	}
	if name == "" {
		name = filepath.Base(top)
	}
	if e = s.Register(ctx, lite.Owner); e != nil {
		return e
	}
	v, e := s.Call(ctx, lite.Owner, "create_project", memory.Input{Name: name, Repository: identity})
	if e != nil {
		return e
	}
	row := v.(memory.Row)
	fmt.Printf("Checkout %s is bound to %s (project %s, %q).\nIf you add an origin remote later, link it: thoth-lite projects link %s <remote>\n", top, identity, row["id"], row["name"], row["id"])
	return nil
}
