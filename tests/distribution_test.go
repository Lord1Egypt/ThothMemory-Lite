package tests

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/Lord1Egypt/ThothMemory-Lite/internal/mcptools"
	"github.com/Lord1Egypt/ThothMemory-Lite/internal/memory"
)

// The rules are those of agentskills.io/specification as of 2026-12-24.
func TestSkillIsValidAndNamesRealTools(t *testing.T) {
	const name = "thothmemory-lite"
	b, e := os.ReadFile("../skills/" + name + "/SKILL.md")
	if e != nil {
		t.Fatal(e)
	}
	parts := strings.SplitN(strings.ReplaceAll(string(b), "\r\n", "\n"), "---\n", 3)
	if len(parts) != 3 || parts[0] != "" {
		t.Fatal("no frontmatter")
	}
	field := map[string]string{}
	for _, m := range regexp.MustCompile(`(?m)^([a-z-]+): *(.*)$`).FindAllStringSubmatch(parts[1], -1) {
		field[m[1]] = m[2]
	}
	if field["name"] != name || len(name) > 64 {
		t.Errorf("name %q must match the directory", field["name"])
	}
	if n := len(field["description"]); n < 1 || n > 1024 {
		t.Errorf("description has %d characters", n)
	}
	if n := len(field["compatibility"]); n > 500 {
		t.Errorf("compatibility has %d characters", n)
	}
	for k, v := range field {
		if !strings.Contains(" name description license compatibility metadata allowed-tools ", " "+k+" ") {
			t.Errorf("unknown field %s", k)
		}
		if strings.Contains(v, ": ") {
			t.Errorf("%s needs quotes to be valid YAML", k)
		}
	}
	tools := map[string]bool{}
	for _, c := range mcptools.Contracts {
		tools["memory_"+c.Name] = true
	}
	for _, used := range regexp.MustCompile("`(memory_[a-z_]+)`").FindAllStringSubmatch(parts[2], -1) {
		if !tools[used[1]] {
			t.Errorf("the skill names %s, which does not exist", used[1])
		}
	}
}

func TestRegistryMetadataMatchesTheBuild(t *testing.T) {
	b, e := os.ReadFile("../distribution/server.json")
	if e != nil {
		t.Fatal(e)
	}
	var v struct{ Name, Version, Description string }
	if e = json.Unmarshal(b, &v); e != nil {
		t.Fatal(e)
	}
	if v.Version != strings.TrimSuffix(memory.LiteVersion, "-dev") {
		t.Errorf("server.json is for %s, this is %s", v.Version, memory.LiteVersion)
	}
	if !strings.HasPrefix(v.Name, "io.github.Lord1Egypt/") || len(v.Description) > 100 {
		t.Error("the registry would refuse the name or description")
	}
}
