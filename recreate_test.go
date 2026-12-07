package lja

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
	"gotest.tools/v3/assert"
)

const (
	vmProcessEnv                          = "LJA_TEST_VM_PROCESS"
	vmDatabaseEnv                         = "LJA_TEST_VM_DATABASE"
	vmFailureEnv                          = "LJA_TEST_VM_FAILURE"
	vmBinaryEnv                           = "LJA_TEST_BINARY"
	vmPackageInstallNoopEnv               = "LJA_TEST_PACKAGE_INSTALL_NOOP"
	vmNodeRuntimeModeEnv                  = "LJA_TEST_NODE_RUNTIME_MODE"
	vmAgentInstallFailureEnv              = "LJA_TEST_AGENT_INSTALL_FAILURE"
	vmAgentRemovalFailureEnv              = "LJA_TEST_AGENT_REMOVAL_FAILURE"
	logicalToolInstallFailureEnv          = "LJA_TEST_LOGICAL_TOOL_INSTALL_FAILURE"
	logicalToolProbeFailureEnv            = "LJA_TEST_LOGICAL_TOOL_PROBE_FAILURE"
	logicalToolConnectionFailureEnv       = "LJA_TEST_LOGICAL_TOOL_CONNECTION_FAILURE"
	testOriginalID                        = "original"
	testReplacementID                     = "replacement"
	testSetupCommand                      = "test-setup"
	deleteBackupStage                     = "delete-backup"
	connectStage                          = "connect"
	makefileName                          = "Makefile"
	renameHelpStage                       = "rename-help"
	packageInstallStage                   = "package-install"
	nodeRuntimeFailureMode                = "failing"
	nodeRuntimeMissingMode                = "missing-until-installed"
	nodeRuntimeFailureMessage             = "node runtime failed"
	logicalToolVersionOutput              = "v1.0.0"
	logicalToolInstallationFailureMessage = "logical tool installation failed"
	installationFailureTestName           = "installation failure"
	configuredPackagesTestName            = "configured packages"
	implicitGitTestName                   = "implicit Git"
	multiplePackageInstallScript          = "sudo apt-get update && sudo apt-get install -y 'make' 'ninja-build'"
	nodePackagesFixture                   = "[nodejs, npm]"
	goplsInstallTargetFixture             = "golang.org/x/tools/gopls@latest"
)

type testMount struct {
	Location   string `json:"location"`
	MountPoint string `json:"mountPoint"`
	Writable   bool   `json:"writable"`
}

type testVM struct {
	Name       string         `json:"name"`
	Status     string         `json:"status"`
	Config     map[string]any `json:"config"`
	ID         string
	SetupCount int
}

type vmDatabase struct {
	VMs                      map[string]testVM
	Operations               [][]string
	CreateInputs             []string
	CreateWorkingDirectories []string
	Failed                   int
	PackageInstallationDone  bool
	LogicalTools             map[string]bool
}

type vmProcessExitError struct {
	code    int
	message string
}

func (err vmProcessExitError) Error() string {
	return err.message
}

func (database *vmDatabase) save() error {
	payload, err := json.Marshal(database)
	if err != nil {
		return err
	}
	return os.WriteFile(os.Getenv(vmDatabaseEnv), payload, 0o600)
}

func readVMDatabase() (vmDatabase, error) {
	var database vmDatabase
	payload, err := os.ReadFile(os.Getenv(vmDatabaseEnv))
	if err != nil {
		return database, err
	}
	err = json.Unmarshal(payload, &database)
	return database, err
}

func TestVMProcess(_ *testing.T) {
	if os.Getenv(vmProcessEnv) != "1" {
		return
	}
	if err := runVMProcess(); err != nil {
		if exitErr, ok := errors.AsType[vmProcessExitError](err); ok {
			if _, writeErr := fmt.Fprintln(os.Stderr, exitErr.message); writeErr != nil {
				os.Exit(24)
			}
			os.Exit(exitErr.code)
		}
		if _, writeErr := fmt.Fprintln(os.Stderr, err); writeErr != nil {
			os.Exit(24)
		}
		os.Exit(23)
	}
	os.Exit(0)
}

func runVMProcess() error {
	database, err := readVMDatabase()
	if err != nil {
		return err
	}
	if database.LogicalTools == nil {
		database.LogicalTools = make(map[string]bool)
	}
	var arguments []string
	for index, argument := range os.Args {
		if argument == "--" {
			arguments = os.Args[index+1:]
			break
		}
	}
	if len(arguments) == 0 {
		return errors.New("missing fake Lima operation")
	}
	operation := arguments[0]
	guestArguments := []string{}
	if operation == limaShellOperation {
		guestArgumentIndex := 4
		if len(arguments) > 1 && arguments[1] == limaNoninteractiveFlag {
			guestArgumentIndex++
		}
		if len(arguments) <= guestArgumentIndex {
			return errors.New("missing fake guest command")
		}
		if strings.HasPrefix(arguments[guestArgumentIndex], ompAgentEnvironment+"=") {
			guestArgumentIndex++
		}
		guestArguments = unwrapGuestPathArguments(arguments[guestArgumentIndex:])
	}
	if operation == limaListArguments {
		instances := make([]testVM, 0, len(database.VMs))
		for _, instance := range database.VMs {
			instances = append(instances, instance)
		}
		return json.NewEncoder(os.Stdout).Encode(instances)
	}
	database.Operations = append(database.Operations, arguments)
	failures := strings.Split(os.Getenv(vmFailureEnv), "|")
	failure := ""
	if database.Failed < len(failures) {
		failure = failures[database.Failed]
	}
	name := arguments[len(arguments)-1]
	stage := operation
	if operation == limaRenameOperation {
		switch {
		case arguments[1] == helpFlag:
			stage = renameHelpStage
		case strings.HasPrefix(name, backupNamePrefix):
			stage = "rename-old"
		default:
			stage = "rename-new"
		}
	}
	if operation == limaStartOperation || operation == stopCommandName {
		if strings.HasPrefix(name, replacementNamePrefix) {
			stage += "-candidate"
		} else {
			stage += "-final"
		}
	}
	if operation == deleteCommandName {
		if strings.HasPrefix(name, backupNamePrefix) {
			stage = deleteBackupStage
		}
	}
	if operation == limaShellOperation {
		switch {
		case arguments[len(arguments)-1] == testSetupCommand:
			stage = configSetup
		case isPackageInstallationCommand(guestArguments):
			stage = packageInstallStage
		default:
			stage = connectStage
		}
	}
	if failure == stage || failure == stage+"-partial" {
		database.Failed++
		if strings.HasSuffix(failure, "-partial") {
			from := arguments[len(arguments)-2]
			partial := database.VMs[from]
			partial.Name = name
			database.VMs[name] = partial
		}
		if err := database.save(); err != nil {
			return err
		}
		return fmt.Errorf("injected failure: %s", failure)
	}
	switch operation {
	case limaRenameOperation:
		if arguments[1] != helpFlag {
			from := arguments[len(arguments)-2]
			instance, present := database.VMs[from]
			if !present || instance.Status == limaStatusRunning {
				return fmt.Errorf("cannot rename %s", from)
			}
			if _, exists := database.VMs[name]; exists {
				return errors.New("rename destination exists")
			}
			delete(database.VMs, from)
			instance.Name = name
			database.VMs[name] = instance
		}
	case createCommandName:
		instance := testVM{Status: limaStatusStopped, ID: testReplacementID, Config: map[string]any{}}
		if arguments[len(arguments)-1] == "-" {
			input, err := io.ReadAll(os.Stdin)
			if err != nil {
				return err
			}
			database.CreateInputs = append(database.CreateInputs, string(input))
			if err := yaml.Unmarshal(input, &instance.Config); err != nil {
				return err
			}
			workingDirectory, err := os.Getwd()
			if err != nil {
				return err
			}
			database.CreateWorkingDirectories = append(database.CreateWorkingDirectories, workingDirectory)
		}
		for index := 1; index < len(arguments); index++ {
			switch arguments[index] {
			case limaNameFlag:
				index++
				instance.Name = arguments[index]
			case limaMountOnlyFlag:
				index++
				paths, err := csv.NewReader(strings.NewReader(arguments[index])).Read()
				if err != nil {
					return err
				}
				mounts := make([]testMount, 0, len(paths))
				for _, path := range paths {
					path = strings.TrimSuffix(path, limaMountWritableSuffix)
					mounts = append(mounts, testMount{Location: path, MountPoint: path, Writable: true})
				}
				instance.Config[limaMountsKey] = mounts
			}
		}
		database.VMs[instance.Name] = instance
	case limaStartOperation, stopCommandName:
		instance, present := database.VMs[name]
		if !present {
			return fmt.Errorf("missing VM %s", name)
		}
		instance.Status = limaStatusRunning
		if operation == stopCommandName {
			instance.Status = limaStatusStopped
		}
		database.VMs[name] = instance
	case deleteCommandName:
		delete(database.VMs, name)
	case limaShellOperation:
		if len(guestArguments) > 0 && guestArguments[0] == ompAgentName {
			if err := database.save(); err != nil {
				return err
			}
			return vmProcessExitError{code: ompTestExitCode}
		}
		ompMode := os.Getenv(vmOMPModeEnv)
		if len(guestArguments) >= 3 && guestArguments[0] == shellCommand && guestArguments[1] == shellCommandFlag {
			switch guestArguments[2] {
			case ompSourceInstallScript:
				if ompMode == ompTestInstallFailure {
					return vmProcessExitError{code: 23, message: ompTestInstallError}
				}
				database.LogicalTools[ompAgentName] = true
			case ompVerifyInstallScript:
				if ompMode == ompTestShadowed {
					return vmProcessExitError{code: 23, message: ompTestShadowError}
				}
			}
		}
		if len(guestArguments) == 4 && guestArguments[0] == shellCommand && guestArguments[1] == shellCommandFlag && guestArguments[2] == pnpmInstallScript && guestArguments[3] == programName {
			if os.Getenv(logicalToolInstallFailureEnv) == logicalToolPnpm {
				if err := database.save(); err != nil {
					return err
				}
				return vmProcessExitError{code: 23, message: logicalToolInstallationFailureMessage}
			}
			database.LogicalTools[logicalToolPnpm] = true
		}
		if len(guestArguments) > 1 && guestArguments[0] == bunCommand && guestArguments[1] == updateCommandName && ompMode == ompTestUpdateFailure {
			return vmProcessExitError{code: 23, message: ompTestUpdateError}
		}
		if len(guestArguments) == 3 && guestArguments[0] == pipxCommand && guestArguments[1] == installCommand && guestArguments[2] == logicalToolUV {
			if os.Getenv(logicalToolInstallFailureEnv) == logicalToolUV {
				if err := database.save(); err != nil {
					return err
				}
				return vmProcessExitError{code: 23, message: logicalToolInstallationFailureMessage}
			}
			database.LogicalTools[logicalToolUV] = true
		}
		if len(guestArguments) == 4 && guestArguments[0] == logicalToolUV && guestArguments[1] == toolSubcommand && guestArguments[2] == installCommand && guestArguments[3] == logicalToolPrek {
			if os.Getenv(logicalToolInstallFailureEnv) == logicalToolPrek {
				if err := database.save(); err != nil {
					return err
				}
				return vmProcessExitError{code: 23, message: logicalToolInstallationFailureMessage}
			}
			database.LogicalTools[logicalToolPrek] = true
		}
		if len(guestArguments) == 3 && guestArguments[0] == goCommand && guestArguments[1] == installCommand && guestArguments[2] == goplsInstallTargetFixture && database.LogicalTools[goCommand] {
			if os.Getenv(logicalToolInstallFailureEnv) == logicalToolGopls {
				if err := database.save(); err != nil {
					return err
				}
				return vmProcessExitError{code: 23, message: logicalToolInstallationFailureMessage}
			}
			database.LogicalTools[logicalToolGopls] = true
		}
		if len(guestArguments) == 4 && guestArguments[0] == logicalToolUV && guestArguments[1] == toolSubcommand && guestArguments[2] == installCommand && (guestArguments[3] == logicalToolTy || guestArguments[3] == logicalToolRuff) && database.LogicalTools[logicalToolUV] {
			if os.Getenv(logicalToolInstallFailureEnv) == guestArguments[3] {
				if err := database.save(); err != nil {
					return err
				}
				return vmProcessExitError{code: 23, message: logicalToolInstallationFailureMessage}
			}
			database.LogicalTools[guestArguments[3]] = true
		}
		if len(guestArguments) >= 3 && guestArguments[0] == sudoCommand && guestArguments[1] == npmCommand && guestArguments[2] == npmUninstallCommand && os.Getenv(vmAgentRemovalFailureEnv) == "1" {
			return vmProcessExitError{code: 23, message: "legacy package removal failed"}
		}
		if len(guestArguments) >= 3 && guestArguments[0] == sudoCommand && guestArguments[1] == npmCommand && guestArguments[2] == installCommand && os.Getenv(vmAgentInstallFailureEnv) == "1" {
			if _, err := fmt.Fprintln(os.Stderr, "npm ERR! code EBADENGINE"); err != nil {
				return vmProcessExitError{code: 24, message: err.Error()}
			}
			return vmProcessExitError{code: 23, message: "npm engine requirements are incompatible"}
		}
		if len(guestArguments) == 2 && guestArguments[0] == catCommand && guestArguments[1] == osReleasePath {
			if _, err := fmt.Fprintln(os.Stdout, "ID=ubuntu"); err != nil {
				return err
			}
		}
		if len(guestArguments) == 2 && guestArguments[1] == versionFlag && (guestArguments[0] == nodeCommand || guestArguments[0] == npmCommand) {
			if guestArguments[0] == nodeCommand && os.Getenv(vmNodeRuntimeModeEnv) == nodeRuntimeFailureMode {
				if _, err := fmt.Fprintln(os.Stderr, "node: cannot execute"); err != nil {
					return vmProcessExitError{code: 24, message: err.Error()}
				}
				return vmProcessExitError{code: 23, message: nodeRuntimeFailureMessage}
			}
			if _, err := fmt.Fprintln(os.Stdout, "v22.0.0"); err != nil {
				return err
			}
		}
		if len(guestArguments) == 2 && guestArguments[1] == versionSubcommand && (guestArguments[0] == goCommand || guestArguments[0] == logicalToolGopls) {
			if _, err := fmt.Fprintln(os.Stdout, logicalToolVersionOutput); err != nil {
				return err
			}
		}
		if len(guestArguments) == 2 && guestArguments[1] == versionFlag && (guestArguments[0] == logicalToolTy || guestArguments[0] == logicalToolRuff) {
			if _, err := fmt.Fprintln(os.Stdout, logicalToolVersionOutput); err != nil {
				return err
			}
		}
		if len(guestArguments) == 2 && guestArguments[1] == versionFlag && (guestArguments[0] == pipxCommand || guestArguments[0] == logicalToolUV || guestArguments[0] == logicalToolPrek || guestArguments[0] == logicalToolPnpm) {
			if os.Getenv(logicalToolProbeFailureEnv) == guestArguments[0] {
				if err := database.save(); err != nil {
					return err
				}
				return vmProcessExitError{code: 23, message: "logical tool probe failed"}
			}
			if _, err := fmt.Fprintln(os.Stdout, logicalToolVersionOutput); err != nil {
				return err
			}
		}
		if len(guestArguments) == 1 && guestArguments[0] == guestConnectionProbe && os.Getenv(logicalToolConnectionFailureEnv) == "1" {
			if err := database.save(); err != nil {
				return err
			}
			return vmProcessExitError{code: 23, message: "logical tool guest connection failed"}
		}
		if len(guestArguments) > 0 && guestArguments[0] == dpkgQueryCommand && database.PackageInstallationDone {
			if _, err := fmt.Fprint(os.Stdout, packageInstalledStatus); err != nil {
				return err
			}
		}
		if isPackageInstallationCommand(guestArguments) && os.Getenv(vmPackageInstallNoopEnv) != "1" {
			database.PackageInstallationDone = true
			if len(guestArguments) >= 4 && strings.Contains(guestArguments[3], "'golang-go'") {
				database.LogicalTools[goCommand] = true
			}
		}
		if len(arguments) >= 3 && arguments[len(arguments)-3] == guestCommandProbe {
			if _, err := fmt.Fprintln(os.Stdout, "/usr/bin/"+name); err != nil {
				return err
			}
			ompMissing := !database.LogicalTools[ompAgentName] && ((name == ompAgentName && ompMode != ompTestReuse) ||
				(name == bunCommand && ompMode == ompTestBootstrap))
			nodeRuntimeMissing := (name == nodeCommand || name == npmCommand) &&
				os.Getenv(vmNodeRuntimeModeEnv) == nodeRuntimeMissingMode && !database.PackageInstallationDone
			if ompMissing || (name == pipxCommand && !database.PackageInstallationDone) ||
				(name == logicalToolUV && !database.LogicalTools[logicalToolUV]) || (name == logicalToolPrek && !database.LogicalTools[logicalToolPrek]) ||
				(name == goCommand && !database.LogicalTools[goCommand]) || (name == logicalToolGopls && !database.LogicalTools[logicalToolGopls]) ||
				(name == logicalToolTy && !database.LogicalTools[logicalToolTy]) || (name == logicalToolRuff && !database.LogicalTools[logicalToolRuff]) ||
				(name == logicalToolPnpm && !database.LogicalTools[logicalToolPnpm]) || nodeRuntimeMissing {
				if err := database.save(); err != nil {
					return err
				}
				return vmProcessExitError{code: 1, message: "guest command is not installed"}
			}
		}
		if stage == configSetup {
			name = arguments[3]
			instance := database.VMs[name]
			instance.SetupCount++
			database.VMs[name] = instance
		}
	default:
		return fmt.Errorf("unexpected operation %s", operation)
	}
	return database.save()
}

func isPackageInstallationCommand(arguments []string) bool {
	arguments = unwrapGuestPathArguments(arguments)
	return len(arguments) >= 4 && arguments[0] == shellCommand && arguments[1] == shellStrictFlag && arguments[2] == shellCommandFlag && strings.Contains(arguments[3], aptGetCommand+" "+installCommand)
}

func unwrapGuestPathArguments(arguments []string) []string {
	if len(arguments) >= 4 && arguments[0] == shellCommand && arguments[1] == shellCommandFlag && arguments[2] == guestPathBootstrapScript && arguments[3] == programName {
		return arguments[4:]
	}
	return arguments
}

func joinedOperations(operations [][]string) string {
	lines := make([]string, 0, len(operations))
	for _, operation := range operations {
		lines = append(lines, strings.Join(operation, " "))
	}
	return strings.Join(lines, "\n")
}

func vmFixture(t *testing.T, status string) (string, string, WorkflowOptions) {
	t.Helper()
	root := t.TempDir()
	project := filepath.Join(root, "project")
	assert.NilError(t, os.Mkdir(project, 0o755))
	name, err := projectVMName(project)
	assert.NilError(t, err)
	binary, err := os.Executable()
	assert.NilError(t, err)
	t.Setenv(vmBinaryEnv, binary)
	t.Setenv(vmDatabaseEnv, filepath.Join(root, "vms.json"))
	t.Setenv(vmFailureEnv, "")
	t.Setenv(vmNodeRuntimeModeEnv, "")
	t.Setenv(logicalToolInstallFailureEnv, "")
	t.Setenv(logicalToolProbeFailureEnv, "")
	t.Setenv(logicalToolConnectionFailureEnv, "")
	database := vmDatabase{VMs: map[string]testVM{}, LogicalTools: map[string]bool{}}
	if status != "" {
		database.VMs[name] = testVM{Name: name, Status: status, ID: testOriginalID, Config: map[string]any{
			limaMountsKey: []testMount{{Location: project, MountPoint: project, Writable: true}},
		}}
	}
	assert.NilError(t, database.save())
	script, err := os.ReadFile("testdata/recreate/limactl.sh")
	assert.NilError(t, err)
	command := filepath.Join(root, limaCtlCommand)
	assert.NilError(t, os.WriteFile(command, script, 0o755))
	config := DevelopmentConfig{Lima: map[string]any{limaCPUsKey: 4, limaMemoryKey: limaMemoryFixtureValue}, Setup: []SetupCommand{{Command: testSetupCommand}}}
	return project, name, WorkflowOptions{Development: &config, LimaCommand: command, LockDirectory: filepath.Join(root, "locks")}
}

func TestEffectiveDevelopmentPackages(t *testing.T) {
	backend, err := packageBackendForOSRelease(guestOSRelease{ID: ubuntuOSID})
	assert.NilError(t, err)
	for _, test := range []struct {
		name          string
		packages      []string
		copyGitConfig bool
		want          []string
	}{
		{name: configuredPackagesTestName, packages: []string{makeCommand, ninjaBuildPackage}, want: []string{makeCommand, ninjaBuildPackage}},
		{name: implicitGitTestName, packages: []string{makeCommand}, copyGitConfig: true, want: []string{makeCommand, gitCommand}},
		{name: "deduplicated Git", packages: []string{gitCommand, makeCommand, gitCommand}, copyGitConfig: true, want: []string{gitCommand, makeCommand}},
		{name: "empty without Git copy", copyGitConfig: false, want: []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			packages, err := backend.developmentPackageNames(DevelopmentConfig{
				Packages:      test.packages,
				CopyGitConfig: test.copyGitConfig,
			})
			assert.NilError(t, err)
			assert.DeepEqual(t, packages, test.want)
		})
	}
}

func TestGuestPackageInstallationScript(t *testing.T) {
	for _, test := range []struct {
		name     string
		packages []string
		want     string
	}{
		{name: "one package", packages: []string{makeCommand}, want: "sudo apt-get update && sudo apt-get install -y 'make'"},
		{name: "multiple packages", packages: []string{makeCommand, ninjaBuildPackage}, want: multiplePackageInstallScript},
	} {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, guestPackageInstallationScript(test.packages), test.want)
		})
	}
}

func TestPreparationBatchesGuestPackages(t *testing.T) {
	for _, test := range []struct {
		name          string
		packages      []string
		tools         []string
		copyGitConfig bool
		github        bool
		wantScript    string
	}{
		{name: configuredPackagesTestName, packages: []string{makeCommand, ninjaBuildPackage}, wantScript: multiplePackageInstallScript},
		{name: implicitGitTestName, packages: []string{makeCommand}, copyGitConfig: true, wantScript: "sudo apt-get update && sudo apt-get install -y 'make' 'git'"},
		{name: "configured Git is not duplicated", packages: []string{gitCommand, makeCommand}, copyGitConfig: true, wantScript: "sudo apt-get update && sudo apt-get install -y 'git' 'make'"},
		{name: "GitHub dependencies without configured packages", github: true, wantScript: "sudo apt-get update && sudo apt-get install -y 'git' 'gh'"},
		{name: "logical tool native dependency", tools: []string{logicalToolUV}, wantScript: logicalToolPipxInstallScript},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, vmName, options := vmFixture(t, "")
			root := filepath.Dir(project)
			t.Setenv("HOME", root)
			config := DevelopmentConfig{Packages: test.packages, Tools: test.tools, CopyGitConfig: test.copyGitConfig}
			config.GitHub.Enabled = test.github
			err := prepareDevelopment(developmentPreparationOptions{
				project:        project,
				vmName:         vmName,
				config:         &config,
				limactlCommand: options.LimaCommand,
			})
			assert.NilError(t, err)

			database, err := readVMDatabase()
			assert.NilError(t, err)
			installations := make([][]string, 0)
			for _, operation := range database.Operations {
				if len(operation) >= 8 && isPackageInstallationCommand(operation[4:]) {
					installations = append(installations, operation)
				}
			}
			assert.Equal(t, len(installations), 1)
			guestArguments := unwrapGuestPathArguments(installations[0][4:])
			assert.Equal(t, guestArguments[3], test.wantScript)
		})
	}
}

func TestPreparationKeepsPackageInstallationBeforeSetup(t *testing.T) {
	project, vmName, options := vmFixture(t, limaStatusRunning)
	config := DevelopmentConfig{
		Packages: []string{makeCommand},
		Setup:    []SetupCommand{{Command: testSetupCommand}},
	}
	assert.NilError(t, prepareDevelopment(developmentPreparationOptions{
		project:        project,
		vmName:         vmName,
		config:         &config,
		limactlCommand: options.LimaCommand,
	}))

	database, err := readVMDatabase()
	assert.NilError(t, err)
	packageIndex := -1
	setupIndex := -1
	for index, operation := range database.Operations {
		if len(operation) >= 5 && isPackageInstallationCommand(operation[4:]) {
			packageIndex = index
		}
		if len(operation) > 0 && operation[len(operation)-1] == testSetupCommand {
			setupIndex = index
		}
	}
	assert.Assert(t, packageIndex >= 0)
	assert.Assert(t, setupIndex >= 0)
	assert.Assert(t, packageIndex < setupIndex)
}

func TestPreparationInstallsLogicalToolsBeforeSetup(t *testing.T) {
	project, vmName, options := vmFixture(t, limaStatusRunning)
	config := DevelopmentConfig{
		Packages:      []string{},
		Tools:         []string{logicalToolPrek},
		CopyGitConfig: false,
		Setup:         []SetupCommand{{Command: testSetupCommand}},
	}
	assert.NilError(t, prepareDevelopment(developmentPreparationOptions{
		project:        project,
		vmName:         vmName,
		config:         &config,
		limactlCommand: options.LimaCommand,
	}))

	database, err := readVMDatabase()
	assert.NilError(t, err)
	packageIndex := -1
	uvIndex := -1
	prekIndex := -1
	setupIndex := -1
	for index, operation := range database.Operations {
		guestArguments := unwrapGuestPathArguments(operation[4:])
		if isPackageInstallationCommand(operation[4:]) {
			packageIndex = index
		}
		if len(guestArguments) == 3 && guestArguments[0] == pipxCommand && guestArguments[1] == installCommand && guestArguments[2] == logicalToolUV {
			uvIndex = index
		}
		if len(guestArguments) == 4 && guestArguments[0] == logicalToolUV && guestArguments[1] == toolSubcommand && guestArguments[2] == installCommand && guestArguments[3] == logicalToolPrek {
			prekIndex = index
		}
		if len(operation) > 0 && operation[len(operation)-1] == testSetupCommand {
			setupIndex = index
			assert.Equal(t, operation[6], guestPathBootstrapScript)
		}
		if (len(guestArguments) == 3 && guestArguments[0] == pipxCommand && guestArguments[1] == installCommand) || (len(guestArguments) == 4 && guestArguments[0] == logicalToolUV && guestArguments[1] == toolSubcommand && guestArguments[2] == installCommand) {
			assert.Equal(t, operation[6], guestPathBootstrapScript)
		}
	}
	assert.Assert(t, packageIndex >= 0)
	assert.Assert(t, uvIndex >= 0)
	assert.Assert(t, prekIndex >= 0)
	assert.Assert(t, setupIndex >= 0)
	assert.Assert(t, packageIndex < uvIndex)
	assert.Assert(t, uvIndex < prekIndex)
	assert.Assert(t, prekIndex < setupIndex)
}

func TestPreparationPnpm(t *testing.T) {
	for _, test := range []struct {
		name              string
		nodeRuntimeMode   string
		preinstalled      bool
		installFailure    bool
		probeFailure      bool
		repeat            bool
		wantPnpmInstall   int
		wantNativeInstall int
		wantSetupCount    int
		wantError         string
		wantDetail        string
	}{
		{
			name:            "fresh guest with working Node/npm",
			repeat:          true,
			wantPnpmInstall: 1,
			wantSetupCount:  2,
		},
		{
			name:              "fresh guest with missing Node/npm",
			nodeRuntimeMode:   nodeRuntimeMissingMode,
			wantPnpmInstall:   1,
			wantNativeInstall: 1,
			wantSetupCount:    1,
		},
		{
			name:            "preinstalled pnpm with missing Node/npm",
			nodeRuntimeMode: nodeRuntimeMissingMode,
			preinstalled:    true,
			wantSetupCount:  1,
		},
		{
			name:         "broken preinstalled pnpm",
			preinstalled: true,
			probeFailure: true,
			wantError:    "guest executable pnpm is present but failed",
		},
		{
			name:            "pnpm install failure",
			installFailure:  true,
			wantPnpmInstall: 1,
			wantError:       "cannot install logical tool pnpm",
			wantDetail:      logicalToolInstallationFailureMessage,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, vmName, options := vmFixture(t, limaStatusRunning)
			t.Setenv(vmNodeRuntimeModeEnv, test.nodeRuntimeMode)
			if test.installFailure {
				t.Setenv(logicalToolInstallFailureEnv, logicalToolPnpm)
			}
			if test.probeFailure {
				t.Setenv(logicalToolProbeFailureEnv, logicalToolPnpm)
			}

			database, err := readVMDatabase()
			assert.NilError(t, err)
			database.LogicalTools[logicalToolPnpm] = test.preinstalled
			assert.NilError(t, database.save())

			config := DevelopmentConfig{
				Packages:      []string{},
				Tools:         []string{logicalToolPnpm},
				CopyGitConfig: false,
				Setup:         []SetupCommand{{Command: testSetupCommand}},
			}
			preparation := developmentPreparationOptions{
				project:        project,
				vmName:         vmName,
				config:         &config,
				limactlCommand: options.LimaCommand,
			}
			err = prepareDevelopment(preparation)
			if test.wantError != "" {
				assert.ErrorContains(t, err, test.wantError)
				assert.ErrorContains(t, err, vmName)
				if test.wantDetail != "" {
					assert.ErrorContains(t, err, test.wantDetail)
				}
			} else {
				assert.NilError(t, err)
				if test.repeat {
					assert.NilError(t, prepareDevelopment(preparation))
				}
			}

			database, err = readVMDatabase()
			assert.NilError(t, err)
			pnpmInstallations := 0
			nativeInstallations := 0
			runtimeProbes := 0
			pnpmInstallIndex := -1
			pnpmVersionIndex := -1
			setupIndex := -1
			for index, operation := range database.Operations {
				if len(operation) < 5 {
					continue
				}
				guestArguments := unwrapGuestPathArguments(operation[4:])
				if len(guestArguments) == 4 && guestArguments[0] == shellCommand && guestArguments[1] == shellCommandFlag && guestArguments[2] == pnpmInstallScript && guestArguments[3] == programName {
					pnpmInstallations++
					if pnpmInstallIndex < 0 {
						pnpmInstallIndex = index
					}
				}
				if isPackageInstallationCommand(operation[4:]) {
					nativeInstallations++
				}
				if len(guestArguments) == 2 && guestArguments[0] == logicalToolPnpm && guestArguments[1] == versionFlag && pnpmVersionIndex < 0 {
					pnpmVersionIndex = index
				}
				if (len(guestArguments) == 3 && guestArguments[0] == guestCommandProbe && guestArguments[1] == guestCommandProbeFlag && (guestArguments[2] == nodeCommand || guestArguments[2] == npmCommand)) ||
					(len(guestArguments) == 2 && (guestArguments[0] == nodeCommand || guestArguments[0] == npmCommand) && guestArguments[1] == versionFlag) {
					runtimeProbes++
				}
				if len(operation) > 0 && operation[len(operation)-1] == testSetupCommand && setupIndex < 0 {
					setupIndex = index
				}
			}
			assert.Equal(t, pnpmInstallations, test.wantPnpmInstall)
			assert.Equal(t, nativeInstallations, test.wantNativeInstall)
			assert.Equal(t, database.VMs[vmName].SetupCount, test.wantSetupCount)
			if test.preinstalled {
				assert.Equal(t, runtimeProbes, 0)
			}
			if test.wantError == "" {
				assert.Equal(t, database.LogicalTools[logicalToolPnpm], true)
				assert.Assert(t, pnpmVersionIndex >= 0)
				assert.Assert(t, setupIndex >= 0)
				assert.Assert(t, pnpmVersionIndex < setupIndex)
				if pnpmInstallations > 0 {
					assert.Assert(t, pnpmInstallIndex >= 0)
					assert.Assert(t, pnpmInstallIndex < pnpmVersionIndex)
				}
			}
		})
	}
}

func TestPreparationReusesLogicalToolsWithoutUpgrading(t *testing.T) {
	project, vmName, options := vmFixture(t, limaStatusRunning)
	config := DevelopmentConfig{Packages: []string{}, Tools: []string{logicalToolPrek}, CopyGitConfig: false}
	preparation := developmentPreparationOptions{
		project:        project,
		vmName:         vmName,
		config:         &config,
		limactlCommand: options.LimaCommand,
	}
	assert.NilError(t, prepareDevelopment(preparation))
	database, err := readVMDatabase()
	assert.NilError(t, err)
	firstOperationCount := len(database.Operations)
	assert.NilError(t, prepareDevelopment(preparation))
	database, err = readVMDatabase()
	assert.NilError(t, err)
	toolInstallations := 0
	packageInstallations := 0
	for _, operation := range database.Operations {
		guestArguments := unwrapGuestPathArguments(operation[4:])
		if isPackageInstallationCommand(operation[4:]) {
			packageInstallations++
		}
		if (len(guestArguments) == 3 && guestArguments[0] == pipxCommand && guestArguments[1] == installCommand) || (len(guestArguments) == 4 && guestArguments[0] == logicalToolUV && guestArguments[1] == toolSubcommand && guestArguments[2] == installCommand) {
			toolInstallations++
		}
	}
	assert.Equal(t, firstOperationCount < len(database.Operations), true)
	assert.Equal(t, packageInstallations, 1)
	assert.Equal(t, toolInstallations, 2)
}

func TestPreparationReportsLogicalToolFailures(t *testing.T) {
	for _, test := range []struct {
		name              string
		installFailure    string
		probeFailure      string
		connectionFailure bool
		installed         bool
		want              string
	}{
		{name: installationFailureTestName, installFailure: logicalToolUV, want: "cannot install logical tool uv"},
		{name: "failing executable", probeFailure: logicalToolUV, installed: true, want: "guest executable uv is present but failed"},
		{name: "connection failure", connectionFailure: true, want: guestConnectionFailureError},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, vmName, options := vmFixture(t, limaStatusRunning)
			database, err := readVMDatabase()
			assert.NilError(t, err)
			database.PackageInstallationDone = true
			database.LogicalTools[logicalToolUV] = test.installed
			assert.NilError(t, database.save())
			t.Setenv(logicalToolInstallFailureEnv, test.installFailure)
			t.Setenv(logicalToolProbeFailureEnv, test.probeFailure)
			if test.connectionFailure {
				t.Setenv(logicalToolConnectionFailureEnv, "1")
			}

			config := DevelopmentConfig{Packages: []string{}, Tools: []string{logicalToolUV}, CopyGitConfig: false}
			err = prepareDevelopment(developmentPreparationOptions{
				project:        project,
				vmName:         vmName,
				config:         &config,
				limactlCommand: options.LimaCommand,
			})
			assert.ErrorContains(t, err, test.want)
			assert.ErrorContains(t, err, vmName)
		})
	}
}

func TestConfiguredLogicalToolsAreAvailableToLaunchedCommand(t *testing.T) {
	project, vmName, options := vmFixture(t, limaStatusRunning)
	config := DevelopmentConfig{Packages: []string{}, Tools: []string{logicalToolPrek}, CopyGitConfig: false}
	options.Development = &config
	code, err := RunAgent(project, AgentRunOptions{
		AgentName:        codexAgentName,
		Arguments:        []string{versionFlag},
		WorkingDirectory: project,
		Workflow:         options,
	})
	assert.NilError(t, err)
	assert.Equal(t, code, 0)

	database, err := readVMDatabase()
	assert.NilError(t, err)
	assert.Equal(t, database.LogicalTools[logicalToolUV], true)
	assert.Equal(t, database.LogicalTools[logicalToolPrek], true)
	last := database.Operations[len(database.Operations)-1]
	assert.Equal(t, last[3], vmName)
	programIndex := -1
	for index, argument := range last {
		if argument == programName {
			programIndex = index
			break
		}
	}
	assert.Assert(t, programIndex >= 3)
	assert.Equal(t, last[programIndex-3], shellCommand)
	assert.Equal(t, last[programIndex-1], guestPathBootstrapScript)
	assert.Equal(t, last[programIndex], programName)
	assert.Equal(t, last[programIndex+1], codexAgentName)
}

func TestPreparationSkipsReadyAndEmptyGuestPackages(t *testing.T) {
	for _, test := range []struct {
		name               string
		packages           []string
		packageInstallDone bool
		wantPackageQueries int
		wantInstallations  int
	}{
		{name: "already installed", packages: []string{makeCommand, ninjaBuildPackage}, packageInstallDone: true, wantPackageQueries: 2},
		{name: "empty list", packages: []string{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, vmName, options := vmFixture(t, "")
			database, err := readVMDatabase()
			assert.NilError(t, err)
			database.PackageInstallationDone = test.packageInstallDone
			assert.NilError(t, database.save())
			config := DevelopmentConfig{Packages: test.packages}
			err = prepareDevelopment(developmentPreparationOptions{
				project:        project,
				vmName:         vmName,
				config:         &config,
				limactlCommand: options.LimaCommand,
			})
			assert.NilError(t, err)

			database, err = readVMDatabase()
			assert.NilError(t, err)
			packageQueries := 0
			installations := 0
			for _, operation := range database.Operations {
				guestArguments := unwrapGuestPathArguments(operation[4:])
				if len(guestArguments) >= 1 && guestArguments[0] == dpkgQueryCommand {
					packageQueries++
				}
				if len(operation) >= 8 && isPackageInstallationCommand(operation[4:]) {
					installations++
				}
			}
			assert.Equal(t, packageQueries, test.wantPackageQueries)
			assert.Equal(t, installations, test.wantInstallations)
		})
	}
}

func TestPreparationReportsBatchPackageFailures(t *testing.T) {
	for _, test := range []struct {
		name    string
		failure string
		noop    bool
		want    string
	}{
		{name: installationFailureTestName, failure: packageInstallStage, want: "cannot install dependencies make, ninja-build with ubuntu/debian backend"},
		{name: "verification failure", noop: true, want: "installation did not provide the requested package"},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, vmName, options := vmFixture(t, "")
			t.Setenv(vmFailureEnv, test.failure)
			if test.noop {
				t.Setenv(vmPackageInstallNoopEnv, "1")
			}
			config := DevelopmentConfig{Packages: []string{makeCommand, ninjaBuildPackage}}
			err := prepareDevelopment(developmentPreparationOptions{
				project:        project,
				vmName:         vmName,
				config:         &config,
				limactlCommand: options.LimaCommand,
			})
			assert.ErrorContains(t, err, test.want)
		})
	}
}

func TestMakeCommandPassesThroughGuestArgumentsAndExitStatus(t *testing.T) {
	for _, test := range []struct {
		name     string
		failure  string
		wantCode int
	}{
		{name: successTestName, wantCode: 0},
		{name: "make failure", failure: connectStage, wantCode: 23},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, vmName, options := vmFixture(t, "")
			root := filepath.Dir(project)
			assert.NilError(t, os.WriteFile(filepath.Join(project, projectConfigName), []byte("packages: []\ncopy_git_config: false\n"), 0o600))
			t.Setenv("HOME", root)
			t.Setenv(xdgConfigHomeEnv, filepath.Join(root, configDirectoryName))
			t.Setenv("PATH", filepath.Dir(options.LimaCommand)+string(os.PathListSeparator)+os.Getenv("PATH"))
			t.Setenv(vmFailureEnv, test.failure)

			cli := CLI{ProjectState: true}
			cli.Make.Arguments = []string{"--", "-f", makefileName, targetWithSpaces}
			code, err := runCommand(&cli, makeCommand, project, project)
			assert.NilError(t, err)
			assert.Equal(t, code, test.wantCode)

			database, err := readVMDatabase()
			assert.NilError(t, err)
			assert.DeepEqual(t, database.Operations[len(database.Operations)-1], []string{
				limaShellOperation, limaWorkdirFlag, project, vmName, shellCommand, shellCommandFlag, guestPathBootstrapScript, programName,
				makeCommand, "-f", makefileName, targetWithSpaces,
			})
		})
	}
}

func TestShellAndMakeOnlyInstallNodeWhenRequested(t *testing.T) {
	for _, test := range []struct {
		name            string
		command         string
		packages        string
		wantNodeInstall bool
	}{
		{name: "shell without agents", command: limaShellOperation, packages: "[]"},
		{name: "make without agents", command: makeCommand, packages: "[]"},
		{name: "shell with requested Node packages", command: limaShellOperation, packages: nodePackagesFixture, wantNodeInstall: true},
		{name: "make with requested Node packages", command: makeCommand, packages: nodePackagesFixture, wantNodeInstall: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, _, options := vmFixture(t, limaStatusRunning)
			root := filepath.Dir(project)
			content := "packages: " + test.packages + "\ncopy_git_config: false\n"
			assert.NilError(t, os.WriteFile(filepath.Join(project, projectConfigName), []byte(content), 0o600))
			t.Setenv("HOME", root)
			t.Setenv(xdgConfigHomeEnv, filepath.Join(root, configDirectoryName))
			t.Setenv("PATH", filepath.Dir(options.LimaCommand)+string(os.PathListSeparator)+os.Getenv("PATH"))

			cli := CLI{ProjectState: true}
			if test.command == limaShellOperation {
				cli.Shell.Arguments = []string{"--", guestConnectionProbe}
			} else {
				cli.Make.Arguments = []string{"--", guestConnectionProbe}
			}
			code, err := runCommand(&cli, test.command, project, project)
			assert.NilError(t, err)
			assert.Equal(t, code, 0)

			database, err := readVMDatabase()
			assert.NilError(t, err)
			operationText := joinedOperations(database.Operations)
			assert.Equal(t, strings.Contains(operationText, nodePackageName) && strings.Contains(operationText, npmCommand), test.wantNodeInstall)
			assert.Assert(t, !strings.Contains(operationText, "snap"))
		})
	}
}

func TestInteractiveShellUsesGuestPathBootstrap(t *testing.T) {
	project, vmName, options := vmFixture(t, limaStatusRunning)
	code, err := OpenShell(project, nil, "", options)
	assert.NilError(t, err)
	assert.Equal(t, code, 0)

	database, err := readVMDatabase()
	assert.NilError(t, err)
	assert.DeepEqual(t, database.Operations[len(database.Operations)-1], []string{
		"shell", limaWorkdirFlag, project, vmName, shellCommand, shellCommandFlag, guestPathBootstrapScript, programName,
		shellCommand, shellCommandFlag, "exec \"${SHELL:-/bin/sh}\" -l",
	})
}

func TestCreateVM(t *testing.T) {
	for _, status := range []string{"", limaStatusStopped, limaStatusRunning, limaStatusBroken} {
		t.Run(status, func(t *testing.T) {
			project, name, options := vmFixture(t, status)
			if status != "" {
				options.Development.EnvPassthrough = []string{"LJA_TEST_UNSET_VARIABLE"}
			}
			instance, err := CreateVM(project, options)
			assert.NilError(t, err)
			assert.Equal(t, instance.Name, name)
			database, err := readVMDatabase()
			assert.NilError(t, err)
			if status != "" {
				assert.Equal(t, len(database.Operations), 0)
				assert.Equal(t, instance.Status, status)
			} else {
				assert.Equal(t, instance.Status, limaStatusRunning)
				assert.Equal(t, database.VMs[name].SetupCount, 1)
				assert.Equal(t, database.VMs[name].Config[limaCPUsKey], float64(4))
				assert.Equal(t, database.VMs[name].Config[limaMemoryKey], limaMemoryFixtureValue)
				assert.Equal(t, database.VMs[name].Config[limaBaseKey], limaDefaultTemplate)
				assert.DeepEqual(t, database.CreateWorkingDirectories, []string{project})
				assert.DeepEqual(t, database.Operations[0], []string{
					createCommandName, limaNoninteractiveFlag, limaNameFlag, name,
					limaMountOnlyFlag, project + limaMountWritableSuffix, "-",
				})
			}
		})
	}
}

func TestCreationAndRecreationUseGoldenInputAndMountArguments(t *testing.T) {
	for _, test := range []struct {
		name        string
		status      string
		recreate    bool
		input       string
		expected    string
		sharedState bool
	}{
		{
			name:     "creation with Fedora template",
			input:    fedoraInputFixture,
			expected: fedoraExpectedFixture,
		},
		{
			name:        "recreation with relative template and shared state",
			status:      limaStatusRunning,
			recreate:    true,
			input:       relativeInputFixture,
			expected:    relativeExpectedFixture,
			sharedState: true,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, name, options := vmFixture(t, test.status)
			if test.sharedState {
				options.StateRoot = filepath.Join(filepath.Dir(project), "state")
			}
			source, err := decodeDevelopmentConfig(readLimaCreationFixture(t, test.input), true)
			assert.NilError(t, err)
			options.Development = &DevelopmentConfig{Lima: source.Lima}
			options.Recreate = test.recreate

			_, err = CreateVM(project, options)
			assert.NilError(t, err)
			database, err := readVMDatabase()
			assert.NilError(t, err)
			assert.Equal(t, len(database.CreateInputs), 1)
			assert.Equal(t, database.CreateInputs[0], string(readLimaCreationFixture(t, test.expected)))
			assert.DeepEqual(t, database.CreateWorkingDirectories, []string{project})

			createOperations := make([][]string, 0, 1)
			for _, operation := range database.Operations {
				if len(operation) > 0 && operation[0] == createCommandName {
					createOperations = append(createOperations, operation)
				}
			}
			assert.Equal(t, len(createOperations), 1)
			creationName := name
			if test.recreate {
				assert.Assert(t, strings.HasPrefix(createOperations[0][3], replacementNamePrefix))
				creationName = createOperations[0][3]
			}
			mountPaths, err := ExpectedMountPaths(project, options.StateRoot)
			assert.NilError(t, err)
			mountArguments, err := MountArguments(mountPaths)
			assert.NilError(t, err)
			expectedOperation := []string{createCommandName, limaNoninteractiveFlag, limaNameFlag, creationName}
			expectedOperation = append(expectedOperation, mountArguments...)
			expectedOperation = append(expectedOperation, "-")
			assert.DeepEqual(t, createOperations[0], expectedOperation)
		})
	}
}

func TestRecreateVM(t *testing.T) {
	for _, status := range []string{"", limaStatusStopped, limaStatusRunning, limaStatusBroken} {
		t.Run(status, func(t *testing.T) {
			project, name, options := vmFixture(t, status)
			options.Recreate = true
			instance, err := CreateVM(project, options)
			assert.NilError(t, err)
			assert.Equal(t, instance.Status, limaStatusRunning)
			database, err := readVMDatabase()
			assert.NilError(t, err)
			assert.Equal(t, len(database.VMs), 1)
			assert.Equal(t, database.VMs[name].ID, testReplacementID)
			assert.Equal(t, database.VMs[name].SetupCount, 1)
			if status != "" {
				stages := []string{}
				for _, operation := range database.Operations {
					stages = append(stages, operation[0])
				}
				expected := []string{limaRenameOperation, createCommandName, limaStartOperation, limaShellOperation, stopCommandName}
				if status == limaStatusRunning {
					expected = append(expected, stopCommandName)
				}
				expected = append(expected, limaRenameOperation, limaRenameOperation, limaStartOperation, limaShellOperation, deleteCommandName)
				assert.DeepEqual(t, stages, expected)
			}
		})
	}
}

func TestRecreateFailures(t *testing.T) {
	for _, failure := range []string{renameHelpStage, createCommandName, "start-candidate", "setup", "stop-candidate", "stop-final", "rename-old-partial", "rename-new-partial", "start-final", connectStage, deleteBackupStage} {
		t.Run(failure, func(t *testing.T) {
			project, name, options := vmFixture(t, limaStatusRunning)
			t.Setenv(vmFailureEnv, failure)
			options.Recreate = true
			_, err := CreateVM(project, options)
			if failure == connectStage {
				assert.ErrorContains(t, err, "cannot connect")
			} else {
				assert.ErrorContains(t, err, "23")
			}
			database, err := readVMDatabase()
			assert.NilError(t, err)
			switch {
			case strings.HasSuffix(failure, "-partial"):
				assert.Equal(t, len(database.VMs), 3)
				for _, operation := range database.Operations {
					assert.Assert(t, operation[0] != deleteCommandName)
				}
			case failure == deleteBackupStage:
				assert.Equal(t, len(database.VMs), 2)
				assert.Equal(t, database.VMs[name].ID, testReplacementID)
				assert.Equal(t, database.VMs[name].Status, limaStatusRunning)
			default:
				assert.Equal(t, len(database.VMs), 1)
				assert.Equal(t, database.VMs[name].ID, testOriginalID)
				assert.Equal(t, database.VMs[name].Status, limaStatusRunning)
			}
		})
	}
}

func TestRecreateParsing(t *testing.T) {
	for _, command := range []string{createCommandName, limaShellOperation, makeCommand, codexAgentName, claudeAgentName, openCodeAgentName, updateCommandName, configCommandName, statusCommandName, stopCommandName, deleteCommandName} {
		t.Run(command, func(t *testing.T) {
			for _, before := range []bool{true, false} {
				cli := CLI{}
				parser, err := newParser(&cli)
				assert.NilError(t, err)
				arguments := []string{command}
				if before {
					arguments = append([]string{recreateFlag}, arguments...)
				} else {
					arguments = append(arguments, recreateFlag)
				}
				if command == updateCommandName {
					arguments = append(arguments, codexAgentName)
				}
				context, err := parser.Parse(arguments)
				assert.NilError(t, err)
				assert.Equal(t, cli.Recreate, true)
				_, err = requestedAgents(&cli, commandName(context))
				if command == configCommandName || command == statusCommandName || command == stopCommandName || command == deleteCommandName {
					assert.ErrorContains(t, err, "--recreate is only valid")
				} else {
					assert.NilError(t, err)
				}
			}
		})
	}
	cli := CLI{}
	parser, err := newParser(&cli)
	assert.NilError(t, err)
	_, err = parser.Parse([]string{codexAgentName, "--", recreateFlag})
	assert.NilError(t, err)
	assert.Equal(t, cli.Recreate, false)
	assert.DeepEqual(t, forwardedArguments(cli.Codex.Arguments), []string{recreateFlag})
}

func TestMakeParsing(t *testing.T) {
	cli := CLI{}
	parser, err := newParser(&cli)
	assert.NilError(t, err)
	context, err := parser.Parse([]string{makeCommand, "--", "-f", makefileName, targetWithSpaces})
	assert.NilError(t, err)
	assert.Equal(t, commandName(context), makeCommand)
	assert.DeepEqual(t, forwardedArguments(cli.Make.Arguments), []string{"-f", makefileName, targetWithSpaces})

	cli.WithAgent = []string{codexAgentName}
	_, err = requestedAgents(&cli, makeCommand)
	assert.ErrorContains(t, err, "--with-agent is only valid")
}

func TestRecreateCleanupFailures(t *testing.T) {
	for _, test := range []struct {
		failure, message string
		count            int
		originalStatus   string
	}{
		{"setup|delete", "cannot remove failed replacement", 2, limaStatusRunning},
		{"start-final|delete", "could not be deleted", 2, limaStatusRunning},
		{"start-final|start-final", "restarting it failed", 2, limaStatusStopped},
		{"connect|stop-final", "backup retained", 2, limaStatusRunning},
		{"start-final|rename-new-partial", "may be partial", 3, limaStatusStopped},
	} {
		t.Run(test.failure, func(t *testing.T) {
			project, name, options := vmFixture(t, limaStatusRunning)
			t.Setenv(vmFailureEnv, test.failure)
			options.Recreate = true
			_, err := CreateVM(project, options)
			assert.ErrorContains(t, err, test.message)
			database, err := readVMDatabase()
			assert.NilError(t, err)
			assert.Equal(t, len(database.VMs), test.count)
			assert.Equal(t, database.VMs[name].Status, test.originalStatus)
			foundOriginal := false
			for _, instance := range database.VMs {
				foundOriginal = foundOriginal || instance.ID == testOriginalID
			}
			assert.Assert(t, foundOriginal)
		})
	}
}

func TestRecreateMountChange(t *testing.T) {
	project, name, options := vmFixture(t, limaStatusStopped)
	options.StateRoot = filepath.Join(filepath.Dir(project), "state")
	_, err := CreateVM(project, options)
	assert.ErrorContains(t, err, "mounts do not exactly match")
	options.Recreate = true
	instance, err := CreateVM(project, options)
	assert.NilError(t, err)
	assert.Equal(t, instance.Name, name)
	assert.NilError(t, ValidateProjectMount(instance, project, options.StateRoot))
}

func TestRecreateInstallingIsRejected(t *testing.T) {
	project, name, options := vmFixture(t, limaStatusInstalling)
	options.Recreate = true
	_, err := CreateVM(project, options)
	assert.ErrorContains(t, err, "still installing")
	database, err := readVMDatabase()
	assert.NilError(t, err)
	assert.Equal(t, len(database.Operations), 0)
	assert.Equal(t, database.VMs[name].ID, testOriginalID)
}

func TestPreparationRecreatesOnce(t *testing.T) {
	for _, command := range []string{prepareCommandName, limaShellOperation, updateCommandName, configAgents} {
		t.Run(command, func(t *testing.T) {
			project, name, options := vmFixture(t, limaStatusRunning)
			host := filepath.Join(filepath.Dir(project), "host")
			assert.NilError(t, os.Mkdir(host, 0o755))
			t.Setenv("HOME", host)
			options.Recreate = true
			var err error
			switch command {
			case prepareCommandName:
				_, err = PrepareVM(project, options)
			case limaShellOperation:
				_, err = OpenShell(project, []string{guestConnectionProbe}, project, options)
			case updateCommandName:
				_, err = InstallAgent(project, codexAgentName, true, options)
			case configAgents:
				_, err = PrepareAgents(AgentPreparationOptions{
					Project:          project,
					SelectedAgent:    codexAgentName,
					TrustDirectories: []string{},
					Workflow:         options,
				})
			}
			assert.NilError(t, err)
			database, err := readVMDatabase()
			assert.NilError(t, err)
			assert.Equal(t, database.VMs[name].SetupCount, 1)
			created := 0
			for _, operation := range database.Operations {
				if operation[0] == createCommandName {
					created++
				}
			}
			assert.Equal(t, created, 1)
		})
	}
}

func TestRecreatePublishesConfiguredAgentWrappersUnderFinalName(t *testing.T) {
	project, name, options := vmFixture(t, limaStatusRunning)
	config := *options.Development
	config.Agents = []string{codexAgentName, claudeAgentName}
	options.Development = &config
	options.Recreate = true

	_, err := PrepareVM(project, options)
	assert.NilError(t, err)

	database, err := readVMDatabase()
	assert.NilError(t, err)
	finalWrapperPath := agentWrapperDirectory(name)
	for _, operation := range database.Operations {
		if len(operation) == 0 || !strings.Contains(strings.Join(operation, " "), "wrapper") {
			continue
		}
		assert.Assert(t, strings.Contains(strings.Join(operation, " "), finalWrapperPath))
	}
	assert.Assert(t, strings.Contains(strings.Join(database.Operations[len(database.Operations)-1], " "), finalWrapperPath))
}

func TestUpdateConfiguredAgentInstallsOnce(t *testing.T) {
	project, _, options := vmFixture(t, limaStatusRunning)
	config := DevelopmentConfig{Agents: []string{codexAgentName}}
	options.Development = &config

	_, err := InstallAgent(project, codexAgentName, true, options)
	assert.NilError(t, err)

	database, err := readVMDatabase()
	assert.NilError(t, err)
	installations := 0
	for _, operation := range database.Operations {
		if strings.Contains(strings.Join(operation, " "), "npm install --engine-strict -g @openai/codex") {
			installations++
		}
	}
	assert.Equal(t, installations, 1)
}

func TestOpenCodeInstallationAndReuse(t *testing.T) {
	for _, test := range []struct {
		name              string
		update            bool
		wantInstallations int
		wantError         string
	}{
		{name: "explicit update", update: true, wantInstallations: 1},
		{name: "removal failure", update: true, wantError: "cannot remove legacy agent package opencode-ai"},
		{name: "reuse existing executable"},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, _, options := vmFixture(t, limaStatusRunning)
			config := DevelopmentConfig{Agents: []string{openCodeAgentName}}
			options.Development = &config

			if test.wantError != "" {
				t.Setenv(vmAgentRemovalFailureEnv, "1")
			}
			_, err := InstallAgent(project, openCodeAgentName, test.update, options)
			if test.wantError != "" {
				assert.ErrorContains(t, err, test.wantError)
			} else {
				assert.NilError(t, err)
			}

			database, err := readVMDatabase()
			assert.NilError(t, err)
			installations := 0
			removals := 0
			for _, operation := range database.Operations {
				command := strings.Join(operation, " ")
				if strings.Contains(command, "npm uninstall -g opencode-ai") {
					removals++
				}
				if strings.Contains(command, "npm install") {
					assert.Equal(t, removals, 1)
					assert.Assert(t, strings.Contains(command, "npm install --engine-strict -g @opencode/cli"))
					installations++
				}
			}
			assert.Equal(t, installations, test.wantInstallations)
			if test.update && test.wantError == "" {
				assert.Equal(t, removals, 1)
			} else {
				assert.Equal(t, removals, 0)
			}
		})
	}
}

func TestAgentInstallationReportsRuntimeFailures(t *testing.T) {
	for _, test := range []struct {
		name        string
		environment string
		value       string
		want        []string
	}{
		{
			name:        "failing node",
			environment: vmNodeRuntimeModeEnv,
			value:       nodeRuntimeFailureMode,
			want:        []string{"guest executable node is present but failed", nodeRuntimeFailureMessage},
		},
		{
			name:        "incompatible engine",
			environment: vmAgentInstallFailureEnv,
			value:       "1",
			want: []string{
				"EBADENGINE",
				"node=v22.0.0 npm=v22.0.0",
				"newer template",
				"custom provisioning",
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			project, _, options := vmFixture(t, limaStatusRunning)
			t.Setenv(test.environment, test.value)

			_, err := InstallAgent(project, codexAgentName, true, options)
			for _, want := range test.want {
				assert.ErrorContains(t, err, want)
			}
		})
	}
}
