package lja

import (
	"log/slog"
	"path/filepath"
)

const (
	bunCommand             = "bun"
	curlCommand            = "curl"
	unzipCommand           = "unzip"
	ompInstallerURL        = "https://omp.sh/install"
	ompSourceInstallScript = `set -eu
installer=$(mktemp)
trap 'rm -f -- "$installer"' EXIT
curl -fsSL "$1" -o "$installer"
sh "$installer" --source
`
	ompVerifyInstallScript = `set -eu
bin_directory=$(bun pm bin -g)
launcher="$bin_directory/omp"
active=$(command -v omp)
if ! [ "$active" -ef "$launcher" ]; then
    printf 'omp on PATH (%s) does not resolve to the Bun launcher (%s)\n' "$active" "$launcher" >&2
    exit 1
fi
exec "$launcher" --version
`
)

func ompAgentDirectory(stateRoot string) string {
	return filepath.Join(stateRoot, ompStateDirectoryName, ompProfileDirectoryName)
}

func (options agentInstallationOptions) installOMP() (string, error) {
	processOptions := defaultProcessOptions(options.limactlCommand, options.contexts...)
	processOptions.captureOutput = true
	bunAvailable, err := guestExecutableAvailable(options.project, options.vmName, bunCommand, processOptions)
	if err != nil {
		return "", err
	}
	dependencies := []string{curlCommand}
	if !bunAvailable {
		dependencies = append(dependencies, unzipCommand)
	}
	for _, dependency := range dependencies {
		available, probeErr := guestExecutableAvailable(options.project, options.vmName, dependency, processOptions)
		if probeErr != nil {
			return "", probeErr
		}
		if available {
			continue
		}
		backend, backendErr := packageBackendForGuest(options.project, options.vmName, processOptions)
		if backendErr != nil {
			return "", backendErr
		}
		packageOptions := guestPackageOptions{
			project: options.project, vmName: options.vmName,
			limactlCommand: options.limactlCommand, contexts: options.contexts,
		}
		if err := ensureGuestPackagesWithBackend(packageOptions, []string{dependency}, backend); err != nil {
			return "", err
		}
	}

	slog.Info("installing agent from source", "agent", ompAgentName, "package", ompPackage, "vm", options.vmName)
	execution := guestExecution(processOptions, nil)
	if _, err := runGuest(options.project, options.vmName, []string{shellCommand, shellCommandFlag, ompSourceInstallScript, programName, ompInstallerURL}, execution); err != nil {
		return "", ljaError("cannot install omp from source in VM %s: %w", options.vmName, err)
	}
	if options.update {
		if _, err := runGuest(options.project, options.vmName, []string{bunCommand, updateCommandName, npmGlobalFlag, "--latest", ompPackage}, execution); err != nil {
			return "", ljaError("cannot update omp in VM %s: %w", options.vmName, err)
		}
	}
	if _, err := runGuest(options.project, options.vmName, []string{shellCommand, shellCommandFlag, ompVerifyInstallScript}, execution); err != nil {
		return "", ljaError("cannot verify omp installation in VM %s: %w", options.vmName, err)
	}
	path, err := guestExecutablePath(options.project, options.vmName, ompAgentName, processOptions)
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", ljaError("omp installation did not provide an executable in VM %s", options.vmName)
	}
	return path, nil
}
