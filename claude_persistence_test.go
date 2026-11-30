package lja

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"gotest.tools/v3/assert"
)

func TestClaudeTrustedConfigPreservesStateAndIsIdempotent(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	workingDirectory := filepath.Join(root, "working")
	assert.NilError(t, os.Mkdir(project, 0o755))
	assert.NilError(t, os.Mkdir(workingDirectory, 0o755))
	projectKey, err := json.Marshal(project)
	assert.NilError(t, err)
	content := `{"theme":"dark","projects":{` + string(projectKey) + `:{"mcpServers":{"keep":{}},"hasTrustDialogAccepted":false}}}`

	updated, err := ClaudeTrustedConfig(content, []string{project, workingDirectory, project})
	assert.NilError(t, err)
	var configuration map[string]any
	assert.NilError(t, json.Unmarshal([]byte(updated), &configuration))
	assert.Equal(t, configuration["theme"], "dark")
	projects, ok := configuration[claudeProjectsKey].(map[string]any)
	assert.Assert(t, ok)
	projectValue, ok := projects[project].(map[string]any)
	assert.Assert(t, ok)
	assert.Equal(t, projectValue[claudeTrustKey], true)
	mcpServers, ok := projectValue["mcpServers"].(map[string]any)
	assert.Assert(t, ok)
	keepValue, ok := mcpServers["keep"].(map[string]any)
	assert.Assert(t, ok)
	assert.DeepEqual(t, keepValue, map[string]any{})
	workingValue, ok := projects[workingDirectory].(map[string]any)
	assert.Assert(t, ok)
	assert.Equal(t, workingValue[claudeTrustKey], true)

	repeated, err := ClaudeTrustedConfig(updated, []string{project, workingDirectory})
	assert.NilError(t, err)
	assert.Equal(t, repeated, updated)

	created, err := ClaudeTrustedConfig("", []string{project})
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(created, strconv.Quote(project)))
}

func TestClaudeTrustedConfigRejectsInvalidDocumentsAndTypes(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	assert.NilError(t, os.Mkdir(project, 0o755))
	tests := []struct {
		name    string
		content string
		want    string
	}{
		{name: "malformed JSON", content: "{", want: invalidClaudeConfigMessage},
		{name: "scalar projects", content: `{"projects":[]}`, want: "Claude projects must be an object"},
		{name: "scalar project", content: `{"projects":{"` + project + `":[]}}`, want: "Claude project"},
		{name: "non-boolean trust", content: `{"projects":{"` + project + `":{"hasTrustDialogAccepted":"yes"}}}`, want: booleanTypeErrorMessage},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := ClaudeTrustedConfig(test.content, []string{project})
			assert.ErrorContains(t, err, test.want)
		})
	}
}

func TestClaudeTrustPersistenceSerializesConcurrentUpdates(t *testing.T) {
	root := t.TempDir()
	state := filepath.Join(root, "state")
	lockDirectory := filepath.Join(root, "locks")
	projects := make([]string, 8)
	for index := range projects {
		projects[index] = filepath.Join(root, "project-"+strconv.Itoa(index))
		assert.NilError(t, os.Mkdir(projects[index], 0o755))
	}

	start := make(chan struct{})
	errors := make(chan error, len(projects))
	var group sync.WaitGroup
	group.Add(len(projects))
	for _, project := range projects {
		go func() {
			defer group.Done()
			<-start
			errors <- ensureClaudeDirectoryTrust(state, []string{project}, lockDirectory)
		}()
	}
	close(start)
	group.Wait()
	close(errors)
	for err := range errors {
		assert.NilError(t, err)
	}

	content, err := os.ReadFile(filepath.Join(state, claudeStateDirectoryName, claudeGlobalConfigName))
	assert.NilError(t, err)
	var configuration map[string]any
	assert.NilError(t, json.Unmarshal(content, &configuration))
	projectValues, ok := configuration[claudeProjectsKey].(map[string]any)
	assert.Assert(t, ok)
	for _, project := range projects {
		canonical, err := canonicalProjectPath(project)
		assert.NilError(t, err)
		projectValue, ok := projectValues[canonical].(map[string]any)
		assert.Assert(t, ok)
		assert.Equal(t, projectValue[claudeTrustKey], true)
	}
}

func TestClaudeTrustPersistenceAtomicallyReplacesAndPreservesMode(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	state := filepath.Join(root, "state")
	lockDirectory := filepath.Join(root, "locks")
	assert.NilError(t, os.Mkdir(project, 0o755))
	configDirectory := filepath.Join(state, claudeStateDirectoryName)
	assert.NilError(t, os.MkdirAll(configDirectory, 0o700))
	configPath := filepath.Join(configDirectory, claudeGlobalConfigName)
	content := `{"projects":{"` + project + `":{"hasTrustDialogAccepted":false}},"other":{"keep":true}}` + "\n"
	assert.NilError(t, os.WriteFile(configPath, []byte(content), 0o640))
	beforeInfo, err := os.Stat(configPath)
	assert.NilError(t, err)

	assert.NilError(t, ensureClaudeDirectoryTrust(state, []string{project}, lockDirectory))

	afterInfo, err := os.Stat(configPath)
	assert.NilError(t, err)
	assert.Assert(t, !os.SameFile(beforeInfo, afterInfo))
	assert.Equal(t, afterInfo.Mode().Perm(), os.FileMode(0o640))
	updated, err := os.ReadFile(configPath)
	assert.NilError(t, err)
	assert.Assert(t, strings.Contains(string(updated), `"hasTrustDialogAccepted": true`))
	entries, err := os.ReadDir(configDirectory)
	assert.NilError(t, err)
	for _, entry := range entries {
		assert.Assert(t, !strings.HasPrefix(entry.Name(), claudeConfigTemporaryPrefix))
	}

	unchangedInfo, err := os.Stat(configPath)
	assert.NilError(t, err)
	assert.NilError(t, ensureClaudeDirectoryTrust(state, []string{project}, lockDirectory))
	finalInfo, err := os.Stat(configPath)
	assert.NilError(t, err)
	assert.Assert(t, os.SameFile(unchangedInfo, finalInfo))
}

func TestClaudeTrustPersistenceRejectsSymlinksAndUnsafeLockPaths(t *testing.T) {
	t.Run("configuration symlink", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		state := filepath.Join(root, "state")
		outside := filepath.Join(root, "outside.json")
		lockDirectory := filepath.Join(root, "locks")
		assert.NilError(t, os.Mkdir(project, 0o755))
		configDirectory := filepath.Join(state, claudeStateDirectoryName)
		assert.NilError(t, os.MkdirAll(configDirectory, 0o700))
		assert.NilError(t, os.WriteFile(outside, []byte("keep\n"), 0o600))
		configPath := filepath.Join(configDirectory, claudeGlobalConfigName)
		assert.NilError(t, os.Symlink(outside, configPath))

		err := ensureClaudeDirectoryTrust(state, []string{project}, lockDirectory)
		assert.ErrorContains(t, err, "must not be a symlink")
		content, err := os.ReadFile(outside)
		assert.NilError(t, err)
		assert.Equal(t, string(content), "keep\n")
	})

	t.Run("lock path inside state", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		state := filepath.Join(root, "state")
		assert.NilError(t, os.Mkdir(project, 0o755))
		assert.NilError(t, os.Mkdir(state, 0o700))

		err := ensureClaudeDirectoryTrust(state, []string{project}, filepath.Join(state, "locks"))
		assert.ErrorContains(t, err, "inside project or state mount")
		_, statErr := os.Stat(filepath.Join(state, claudeStateDirectoryName))
		assert.Assert(t, os.IsNotExist(statErr))
	})
}

func TestClaudeSettingsRefresh(t *testing.T) {
	const (
		builtInTheme   = "light-ansi"
		hostSettings   = `{"attribution":{"commit":"","pr":"","sessionUrl":false},"hooks":{},"enabledPlugins":{"host":true},"plansDirectory":"/host/plans","skipAutoPermissionPrompt":true,"skipDangerousModePermissionPrompt":true,"autoMemoryEnabled":false,"vimInsertModeRemaps":{"jj":"<Esc>"},"theme":"light-ansi"}`
		mergedSettings = `{"attribution":{"commit":"","pr":"","sessionUrl":false},"enabledPlugins":{"guest":true},"autoMemoryEnabled":false,"vimInsertModeRemaps":{"jj":"<Esc>"},"theme":"light-ansi"}`
		oldSettings    = `{"enabledPlugins":{"guest":true},"autoMemoryEnabled":true,"theme":"dark"}`
	)
	for _, test := range []struct {
		name        string
		customTheme bool
		missing     bool
		symlink     bool
	}{
		{name: "upsert portable settings"},
		{name: "preserve guest theme when host theme is custom", customTheme: true},
		{name: "preserve settings without a host file", missing: true},
		{name: "reject symlink destination", symlink: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			host := t.TempDir()
			state := t.TempDir()
			_, err := EnsureAgentStateDirectories(state, claudeAgentName)
			assert.NilError(t, err)
			destination := filepath.Join(state, claudeStateDirectoryName, claudeSettingsFileName)
			source := hostSettings
			if test.customTheme {
				source = strings.Replace(source, builtInTheme, "custom:host-theme", 1)
			}
			if !test.missing {
				assert.NilError(t, os.WriteFile(filepath.Join(host, claudeSettingsFileName), []byte(source), 0o600))
			}
			if test.symlink {
				target := filepath.Join(state, claudeSettingsFileName)
				assert.NilError(t, os.WriteFile(target, []byte(oldSettings), 0o600))
				assert.NilError(t, os.Symlink(target, destination))
			} else {
				assert.NilError(t, os.WriteFile(destination, []byte(oldSettings), 0o600))
			}
			changed, err := refreshClaudeSettings(state, map[string]string{claudeConfigEnvironment: host}, t.TempDir())
			if test.symlink {
				assert.ErrorContains(t, err, "symbolic link")
			} else {
				assert.NilError(t, err)
			}
			want := oldSettings
			if !test.missing && !test.symlink {
				want = mergedSettings
			}
			if test.customTheme {
				want = strings.Replace(want, builtInTheme, "dark", 1)
			}
			assert.Equal(t, changed, want != oldSettings)
			content, err := os.ReadFile(destination)
			assert.NilError(t, err)
			assertClaudeSettingsJSON(t, content, want)
		})
	}
}

func TestCopyClaudeSettingsConfiguration(t *testing.T) {
	const disable = "copy_claude_settings: false\n"
	const enable = "copy_claude_settings: true\n"
	const empty = "{}"
	for _, test := range []struct {
		name    string
		global  string
		project string
		want    bool
	}{
		{name: "enabled by default", global: empty, project: empty, want: true},
		{name: "global opt-out", global: disable, project: empty},
		{name: "project opt-out", global: enable, project: disable},
		{name: "project opts back in", global: disable, project: enable, want: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := DefaultDevelopmentConfig()
			global, err := decodeDevelopmentConfig([]byte(test.global), false)
			assert.NilError(t, err)
			config = applyDevelopmentConfig(config, global, "")
			project, err := decodeDevelopmentConfig([]byte(test.project), true)
			assert.NilError(t, err)
			config = applyDevelopmentConfig(config, project, "")
			assert.Equal(t, config.CopyClaudeSettings, test.want)
			assert.Equal(t, config.AsYAML().CopyClaudeSettings, test.want)
		})
	}
}

func TestClaudePreparationRefreshesSettingsUnlessDisabled(t *testing.T) {
	project, _, options := vmFixture(t, limaStatusRunning)
	host := t.TempDir()
	t.Setenv(claudeConfigEnvironment, host)
	source := filepath.Join(host, claudeSettingsFileName)
	destination := filepath.Join(project, claudeStateDirectoryName, claudeSettingsFileName)
	const initial = `{"attribution":{"commit":"","pr":""}}`
	const updated = `{"attribution":{"commit":"updated","pr":""}}`
	assert.NilError(t, os.WriteFile(source, []byte(initial), 0o600))
	options.Development.CopyClaudeSettings = true
	preparation := AgentPreparationOptions{Project: project, SelectedAgent: claudeAgentName, Workflow: options}
	_, err := PrepareAgents(preparation)
	assert.NilError(t, err)
	content, err := os.ReadFile(destination)
	assert.NilError(t, err)
	assertClaudeSettingsJSON(t, content, initial)

	assert.NilError(t, os.WriteFile(source, []byte(updated), 0o600))
	options.Development.CopyClaudeSettings = false
	_, err = PrepareAgents(preparation)
	assert.NilError(t, err)
	content, err = os.ReadFile(destination)
	assert.NilError(t, err)
	assertClaudeSettingsJSON(t, content, initial)
}

func assertClaudeSettingsJSON(t *testing.T, content []byte, expected string) {
	t.Helper()
	var actual, want map[string]any
	assert.NilError(t, json.Unmarshal(content, &actual))
	assert.NilError(t, json.Unmarshal([]byte(expected), &want))
	assert.DeepEqual(t, actual, want)
}
