package mcptools

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/memory"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A client may serve several of its sessions over one MCP connection. Which one
// a request belongs to is taken from what the client program adds to it, never
// from what the model wrote:
//
//   - request metadata (_meta), which a model cannot set: OpenCode 2 and Codex;
//   - an assertion that the generated OpenCode 1 plugin adds to the arguments
//     of each call, signed with the credential and overwriting anything the
//     model put there.

// AssertionArg is the argument that carries a plugin's assertion. It is not in
// any tool schema.
const AssertionArg = "_thoth_session"

// SignAssertion is the MAC of an assertion: that the client session native made
// the call callID to tool. The generated plugin computes the same value.
func SignAssertion(token, native, tool, callID string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte("thoth-lite session v1\x00" + native + "\x00" + tool + "\x00" + callID))
	return hex.EncodeToString(m.Sum(nil))
}

// identities tells the client sessions on one connection apart.
type identities struct {
	token string
	mu    sync.Mutex
	seen  map[string]bool // MACs already used
	order []string
}

const maxSeen = 4096

var errAssertion = memory.NewScopeError("the session assertion on this call is not valid, so it identifies no session. Nothing was read or written. Do not set " + AssertionArg + " yourself; if the thoth-lite OpenCode plugin did, tell the user to rerun `thoth-lite hooks opencode` and restart OpenCode")

// of returns the client session that made the request ("" when the client does
// not say) and the arguments without any assertion.
func (d *identities) of(tool string, meta mcp.Meta, args json.RawMessage) (key string, clean json.RawMessage, e error) {
	clean = args
	if strings.Contains(string(args), AssertionArg) {
		var m map[string]json.RawMessage
		if json.Unmarshal(args, &m) == nil && m[AssertionArg] != nil {
			var text string
			_ = json.Unmarshal(m[AssertionArg], &text)
			delete(m, AssertionArg)
			clean, _ = json.Marshal(m)
			if key, e = d.verify(tool, text); e != nil {
				return "", nil, e
			}
		}
	}
	native := ""
	if v := metaText(meta["ai.opencode/sessionID"]); v != "" {
		native = memory.NativeKey("opencode", v)
	} else if v := metaText(meta["sessionId"]); v != "" && meta["x-codex-turn-metadata"] != nil {
		native = memory.NativeKey("codex", v)
	}
	if native != "" && key != "" && native != key {
		return "", nil, errAssertion
	}
	if native != "" {
		key = native
	}
	return key, clean, nil
}

// metaText refuses oversized values: identities are short.
func metaText(v any) string {
	s, _ := v.(string)
	if len(s) > 500 {
		return ""
	}
	return s
}

// verify checks "v1 MAC CALL-ID SESSION-ID". A call ID is good for one call.
func (d *identities) verify(tool, text string) (string, error) {
	f := strings.SplitN(text, " ", 4)
	if len(f) != 4 || f[0] != "v1" || f[2] == "" || f[3] == "" || len(text) > 1000 ||
		!hmac.Equal([]byte(f[1]), []byte(SignAssertion(d.token, f[3], tool, f[2]))) {
		return "", errAssertion
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.seen[f[1]] {
		return "", errAssertion
	}
	if d.seen == nil {
		d.seen = map[string]bool{}
	}
	if len(d.order) == maxSeen {
		delete(d.seen, d.order[0])
		d.order = d.order[1:]
	}
	d.seen[f[1]] = true
	d.order = append(d.order, f[1])
	return memory.NativeKey("opencode", f[3]), nil
}

// agent returns the scope of the agent that made the request.
func (d *identities) agent(server *memory.Scope, tool string, r *mcp.CallToolRequest) (*memory.Scope, json.RawMessage, error) {
	if server == nil {
		return nil, r.Params.Arguments, nil
	}
	key, args, e := d.of(tool, r.Params.Meta, r.Params.Arguments)
	if e != nil {
		return nil, nil, e
	}
	if key != "" {
		return server.Session(key, time.Now()), args, nil
	}
	if ci := r.ClientInfo(); ci != nil && strings.HasPrefix(strings.ToLower(ci.Name), "opencode") {
		// Also when OpenCode was given another client's credential.
		return server.Session("", time.Now()), args, nil
	}
	return server, args, nil
}
