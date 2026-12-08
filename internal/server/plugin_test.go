package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const pluginDir = "../../plugins/agent-controller"

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// The skill of the plugin must not name a tool that the server lacks.
func TestPluginSkillNamesRealTools(t *testing.T) {
	ts := newTestServer(t)
	list, err := ts.mcpSession("agent-token").ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]bool{}
	for _, tool := range list.Tools {
		tools[tool.Name] = true
	}
	skill, err := os.ReadFile(filepath.Join(pluginDir, "skills", "agent-runs", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	names := regexp.MustCompile("`([a-z]+(?:_[a-z]+)+)`").FindAllStringSubmatch(string(skill), -1)
	if len(names) == 0 {
		t.Fatal("the skill names no tool")
	}
	for _, m := range names {
		if !tools[m[1]] {
			t.Errorf("the skill names %q, which is not a tool", m[1])
		}
	}
}

func TestPluginManifests(t *testing.T) {
	var market struct {
		Plugins []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"plugins"`
	}
	readJSON(t, "../../.claude-plugin/marketplace.json", &market)
	var manifest struct {
		Name       string `json:"name"`
		UserConfig map[string]struct {
			Sensitive bool `json:"sensitive"`
		} `json:"userConfig"`
	}
	readJSON(t, filepath.Join(pluginDir, ".claude-plugin", "plugin.json"), &manifest)
	if len(market.Plugins) != 1 || market.Plugins[0].Name != manifest.Name ||
		filepath.Join("../..", market.Plugins[0].Source) != filepath.Clean(pluginDir) {
		t.Errorf("marketplace entry = %+v, plugin %q", market.Plugins, manifest.Name)
	}
	if !manifest.UserConfig["token"].Sensitive {
		t.Error("the token setting must be sensitive")
	}

	var mcpConfig struct {
		Servers map[string]struct {
			Type    string            `json:"type"`
			URL     string            `json:"url"`
			Headers map[string]string `json:"headers"`
		} `json:"mcpServers"`
	}
	readJSON(t, filepath.Join(pluginDir, ".mcp.json"), &mcpConfig)
	srv := mcpConfig.Servers["agent-controller"]
	if srv.Type != "http" || !strings.HasSuffix(srv.URL, "/mcp") || srv.Headers["Authorization"] != "Bearer ${user_config.token}" {
		t.Errorf("server entry = %+v", srv)
	}
	for _, ref := range regexp.MustCompile(`\$\{user_config\.([A-Za-z0-9_]+)\}`).FindAllStringSubmatch(srv.URL+srv.Headers["Authorization"], -1) {
		if _, ok := manifest.UserConfig[ref[1]]; !ok {
			t.Errorf("userConfig has no %q", ref[1])
		}
	}
}
