package lja

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gotest.tools/v3/assert"
)

const (
	ompTestExitCode       = 17
	vmOMPModeEnv          = "LJA_TEST_OMP_MODE"
	ompTestBootstrap      = "bootstrap"
	ompTestReuse          = "reuse"
	ompTestInstallFailure = "installer-failure"
	ompTestUpdateFailure  = "update-failure"
	ompTestShadowed       = "shadowed"
	ompTestInstallError   = "installer failed"
	ompTestUpdateError    = "update failed"
	ompTestShadowError    = "shadowed executable"
)

func TestOMPInstallation(t *testing.T) {
	for _, test := range []struct {
		mode      string
		update    bool
		wantError string
	}{
		{mode: ompTestBootstrap},
		{mode: "installed-bun"},
		{mode: ompTestReuse},
		{mode: updateCommandName, update: true},
		{mode: ompTestInstallFailure, wantError: ompTestInstallError},
		{mode: ompTestUpdateFailure, update: true, wantError: ompTestUpdateError},
		{mode: ompTestShadowed, wantError: ompTestShadowError},
	} {
		t.Run(test.mode, func(t *testing.T) {
			project, _, options := vmFixture(t, limaStatusRunning)
			t.Setenv(vmOMPModeEnv, test.mode)
			options.Development = &DevelopmentConfig{Agents: []string{ompAgentName}}
			_, err := InstallAgent(project, ompAgentName, test.update, options)
			if test.wantError != "" {
				assert.ErrorContains(t, err, test.wantError)
				return
			}
			assert.NilError(t, err)
			database, err := readVMDatabase()
			assert.NilError(t, err)
			operations := make([]string, 0, len(database.Operations))
			for _, operation := range database.Operations {
				operations = append(operations, strings.Join(operation, " "))
			}
			trace := strings.Join(operations, "\n")
			assert.Equal(t, strings.Contains(trace, ompInstallerURL), test.mode != ompTestReuse)
			assert.Equal(t, strings.Contains(trace, "command -v "+unzipCommand), test.mode == ompTestBootstrap)
			assert.Equal(t, strings.Contains(trace, "bun update -g --latest "+ompPackage), test.update)
			assert.Assert(t, !strings.Contains(trace, "command -v npm"))
		})
	}
}

func TestOMPCLIAndState(t *testing.T) {
	cli := CLI{}
	parser, err := newParser(&cli)
	assert.NilError(t, err)
	arguments := []string{"--profile", "work", "a prompt"}
	command, err := parser.Parse(append([]string{"--with-agent", codexAgentName, ompAgentName, "--"}, arguments...))
	assert.NilError(t, err)
	requested, err := requestedAgents(&cli, commandName(command))
	assert.NilError(t, err)
	assert.DeepEqual(t, requested, []string{ompAgentName, codexAgentName})
	invocation, environment, err := BuildAgentInvocation(ompAgentName, forwardedArguments(cli.OMP.Arguments))
	assert.NilError(t, err)
	assert.DeepEqual(t, invocation, arguments)
	assert.Equal(t, len(environment), 0)

	root := t.TempDir()
	directories, err := EnsureAgentStateDirectories(root, ompAgentName)
	assert.NilError(t, err)
	assert.DeepEqual(t, directories, []string{filepath.Join(root, ompStateDirectoryName), ompAgentDirectory(root)})
	hostAgentDirectory := t.TempDir()
	source, destination, err := AgentInstructionPaths(root, ompAgentName, map[string]string{ompAgentEnvironment: hostAgentDirectory})
	assert.NilError(t, err)
	assert.Equal(t, source, filepath.Join(hostAgentDirectory, agentInstructionFileName))
	assert.Equal(t, destination, filepath.Join(ompAgentDirectory(root), agentInstructionFileName))
	for _, name := range []string{ompAgentName, codexAgentName} {
		wrapper, err := AgentWrapperContent(root, name, filepath.Join("/usr/bin", name))
		assert.NilError(t, err)
		assert.Assert(t, strings.Contains(wrapper, " "+ompAgentEnvironment+"\n"))
		assert.Equal(t, strings.Contains(wrapper, "export "+ompAgentEnvironment+"="), name == ompAgentName)
	}
}

func TestOMPLaunchAfterRecreation(t *testing.T) {
	for _, shared := range []bool{false, true} {
		name := "project state"
		if shared {
			name = "shared state"
		}
		t.Run(name, func(t *testing.T) {
			project, _, options := vmFixture(t, limaStatusRunning)
			stateRoot := project
			if shared {
				stateRoot = t.TempDir()
				options.StateRoot = stateRoot
			}
			options.Recreate = true
			options.Development.Agents = []string{ompAgentName}
			hostDirectory := t.TempDir()
			t.Setenv(ompAgentEnvironment, hostDirectory)
			instructions := []byte("Example instructions")
			assert.NilError(t, os.WriteFile(filepath.Join(hostDirectory, agentInstructionFileName), instructions, 0o600))
			prompt := "a prompt with spaces"
			code, err := RunAgent(project, AgentRunOptions{
				AgentName: ompAgentName, Arguments: []string{prompt}, Workflow: options,
			})
			assert.NilError(t, err)
			assert.Equal(t, code, ompTestExitCode)
			content, err := os.ReadFile(filepath.Join(ompAgentDirectory(stateRoot), agentInstructionFileName))
			assert.NilError(t, err)
			assert.DeepEqual(t, content, instructions)
			database, err := readVMDatabase()
			assert.NilError(t, err)
			last := database.Operations[len(database.Operations)-1]
			assert.DeepEqual(t, last[len(last)-2:], []string{ompAgentName, prompt})
			assert.Assert(t, strings.Contains(strings.Join(last, " "), ompAgentEnvironment+"="+ompAgentDirectory(stateRoot)))
		})
	}
}
