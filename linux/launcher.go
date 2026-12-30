package linux

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const (
	launchDirectoryEnv = "OMP_INSTANCE_CONTROL_LAUNCH_DIR"
	launchTokenEnv     = "OMP_INSTANCE_CONTROL_LAUNCH_TOKEN"
	ompExecutableEnv   = "OMP_INSTANCE_CONTROL_OMP"
)

type launchRecord struct {
	Version                           int                   `json:"version"`
	Token                             string                `json:"token"`
	PID                               int                   `json:"pid"`
	Scope                             protocol.Scope        `json:"scope"`
	ExtensionPath                     string                `json:"extensionPath"`
	LastRestart                       *restartRecord        `json:"lastRestart"`
	RestartError                      string                `json:"restartError,omitempty"`
	BuiltinFlags                      []string              `json:"builtinFlags"`
	RestoreID                         string                `json:"restoreId"`
	ResumeArgs                        []string              `json:"resumeArgs"`
	Owner                             protocol.RestoreOwner `json:"owner"`
	CanRestartWrapper                 bool                  `json:"canRestartWrapper"`
	CanFreshLaunch                    bool                  `json:"canFreshLaunch,omitempty"`
	SupportsInstalledWrapperSelection bool                  `json:"supportsInstalledWrapperSelection"`
	SupportsResumeOnlyRestart         bool                  `json:"supportsResumeOnlyRestart"`
	SupportsResumeOnlyEmergency       bool                  `json:"supportsResumeOnlyEmergency"`
	Native                            *nativeImage          `json:"native,omitempty"`
	EmergencyInstanceID               string                `json:"emergencyInstanceId,omitempty"`
}

type restartRecord struct {
	OperationID          string              `json:"operationId"`
	PreviousInstanceID   string              `json:"previousInstanceId"`
	EmergencySessionID   string              `json:"emergencySessionId,omitempty"`
	EmergencySessionFile string              `json:"emergencySessionFile,omitempty"`
	EmergencyCWD         string              `json:"emergencyCwd,omitempty"`
	ResumeConversation   restartConversation `json:"resumeConversation,omitzero"`
}

type restartConversation struct {
	SessionID   string `json:"sessionId"`
	SessionFile string `json:"sessionFile"`
	CWD         string `json:"cwd"`
}

type handoffRecord struct {
	Version         int                    `json:"version"`
	Token           string                 `json:"token"`
	OperationID     string                 `json:"operationId"`
	InstanceID      string                 `json:"instanceId"`
	Emergency       bool                   `json:"emergency,omitempty"`
	SessionFile     string                 `json:"sessionFile"`
	CWD             string                 `json:"cwd"`
	RestartWrapper  bool                   `json:"restartWrapper,omitempty"`
	ResumeSessionID string                 `json:"resumeSessionId,omitempty"`
	NativeTarget    *protocol.NativeTarget `json:"nativeTarget,omitempty"`
	FreshLaunch     *freshLaunchHandoff    `json:"freshLaunch,omitempty"`
}

// Launch runs upstream OMP as a foreground child, loading the public control
// extension. OMP performs settlement and writes a one-shot restart handoff.
func Launch(args []string, extensionPath, nativeVersion string) (int, error) {
	if os.Getenv(execStatePathEnv) != "" || os.Getenv(execStateTokenEnv) != "" || os.Getenv(execStateLockEnv) != "" {
		return resumeWrapper(args, extensionPath, nativeVersion)
	}
	if os.Getenv(freshLaunchEnv) == "1" {
		_ = os.Unsetenv(freshLaunchEnv)
		if len(args) != 0 {
			return 1, errors.New("invalid fresh launch invocation")
		}
		code, err := launchManaged(nil, extensionPath, nativeVersion, "", nil, nil, true)
		if err != nil {
			return 1, fmt.Errorf("Cannot start fresh ompi session: %w", err)
		}
		return code, nil
	}
	return launch(args, extensionPath, nativeVersion, "", nil)
}

func launch(args []string, extensionPath, nativeVersion, restoreID string, restoreLock *os.File) (int, error) {
	return launchWithResume(args, extensionPath, nativeVersion, restoreID, restoreLock, nil)
}

func launchWithResume(args []string, extensionPath, nativeVersion, restoreID string, restoreLock *os.File, resume *resumeState) (code int, launchError error) {
	return launchManaged(args, extensionPath, nativeVersion, restoreID, restoreLock, resume, false)
}

func launchManaged(args []string, extensionPath, nativeVersion, restoreID string, restoreLock *os.File, resume *resumeState, fresh bool) (code int, launchError error) {
	recoveryFile := ""
	if resume != nil {
		recoveryFile = resume.recoveryFile
	}
	defer func() {
		if recoveryFile == "" {
			return
		}
		if code != 0 || launchError != nil {
			if launchError == nil {
				launchError = fmt.Errorf("replacement OMP exited with status %d", code)
			}
			launchError = restartRecoveryFailure(recoveryFile, launchError)
		} else if err := os.Remove(recoveryFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
			code, launchError = 1, fmt.Errorf("remove completed restart recovery record: %w", err)
		}
	}()
	var pendingReplacement restartObserver
	if resume != nil {
		pendingReplacement = resume.observer
	}
	defer func() {
		pendingReplacement.observe("replacement-failed", "replacement-prepare", nil, 0)
	}()
	if !isInteractiveLaunch(args) || isReservedCommand(args) || !stdinIsTerminal() || !stdoutIsTerminal() {
		if fresh {
			return 1, errors.New("fresh launch requires an interactive terminal")
		}
		return runPassthrough(args)
	}
	if !filepath.IsAbs(extensionPath) {
		return 0, fmt.Errorf("extension path must be absolute: %s", extensionPath)
	}
	if _, err := os.Stat(extensionPath); err != nil {
		return 0, fmt.Errorf("cannot access OMP instance-control adapter %s: %w", extensionPath, err)
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)

	initialCwd, err := os.Getwd()
	if err != nil {
		return 0, err
	}
	if resume != nil {
		initialCwd = resume.cwd
	}
	builtinFlags := make([]string, 0, len(args))
	restartArgs, profile, cwd, restartArgsErr := restartArguments(args, initialCwd, &builtinFlags)
	if err := ensureWorkingDirectory(cwd); err != nil {
		return 0, err
	}
	if restoreID == "" {
		restoreID, err = randomToken()
		if err != nil {
			return 0, err
		}
	}
	owner, err := NewRestoreOwner(os.Getpid())
	if err != nil {
		return 0, err
	}
	if restartArgs == nil {
		restartArgs = []string{}
	}
	scope, err := protocol.GetScope(profile, cwd)
	if err != nil {
		return 0, err
	}
	if restoreLock == nil {
		directories, err := ensureRestoreDirectories(scope)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Named restore unavailable: %v\n", err)
			restoreID = ""
		} else {
			restoreLock, err = lockRestoreSnapshot(directories, restoreID)
			if err != nil {
				return 0, err
			}
			// The child inherits this open-file description. Closing our reference
			// must not explicitly unlock a surviving child after launcher failure.
			defer restoreLock.Close()
		}
	}
	var inheritedFiles []*os.File
	if restoreLock != nil {
		inheritedFiles = []*os.File{restoreLock}
	}
	root, err := RuntimeRoot()
	if err != nil {
		return 0, err
	}
	if err := EnsurePrivateDirectory(root); err != nil {
		return 0, err
	}
	directoryToken, err := randomToken()
	if err != nil {
		return 0, err
	}
	launchDir := filepath.Join(root, "launch-"+directoryToken)
	if err := os.Mkdir(launchDir, 0700); err != nil {
		return 0, err
	}
	defer os.RemoveAll(launchDir)
	if err := EnsurePrivateDirectory(launchDir); err != nil {
		return 0, err
	}

	launchPath := filepath.Join(launchDir, "launch.json")
	handoffPath := filepath.Join(launchDir, "handoff.json")
	observationPath := filepath.Join(launchDir, restartObservationFilename)
	onlinePath := filepath.Join(launchDir, restartOnlineFilename)
	acceptedPath := filepath.Join(launchDir, restartAcceptedFilename)
	executable := os.Getenv(ompExecutableEnv)
	if executable == "" {
		executable = "omp"
	}
	wrapperExecutable, wrapperPathErr := currentWrapperExecutable()
	nativeMetadata := nativeImageMetadata(wrapperExecutable, nativeVersion, wrapperPathErr)
	canRestartWrapper := wrapperPathErr == nil && usableExecutable(wrapperExecutable) == nil
	var restart *restartRecord
	var resumeFile string
	if resume != nil {
		restart = &resume.restart
		resumeFile = resume.sessionFile
	}
	baseEnv := os.Environ()
	if scope.Profile == "default" && os.Getenv("PI_CODING_AGENT_DIR") != "" {
		baseEnv = replaceEnvironment(baseEnv, map[string]string{
			"PI_CODING_AGENT_DIR": scope.AgentDir,
		})
	}
	extensionFlag := "-e"
	if slices.Contains(builtinFlags, "trusted-extension") {
		extensionFlag = "--trusted-extension"
	}
	var noAutoResumeOverlay string
	if fresh {
		noAutoResumeOverlay, err = writeNoAutoResumeOverlay(launchDir, "fresh-launch.yml")
		if err != nil {
			return 1, err
		}
	}
	for {
		select {
		case received := <-signals:
			pendingReplacement.observe("replacement-failed", "interrupted", nil, received.(syscall.Signal))
			pendingReplacement = restartObserver{}
			return 128 + int(received.(syscall.Signal)), nil
		default:
		}
		token, err := randomToken()
		if err != nil {
			return 1, err
		}
		launch := launchRecord{
			Version: 1, Token: token, PID: os.Getpid(), Scope: scope,
			ExtensionPath: extensionPath, LastRestart: restart, BuiltinFlags: builtinFlags,
			RestoreID: restoreID, ResumeArgs: restartArgs, Owner: owner,
			CanRestartWrapper:                 canRestartWrapper,
			CanFreshLaunch:                    restartArgsErr == nil,
			SupportsInstalledWrapperSelection: true,
			SupportsResumeOnlyRestart:         true,
			SupportsResumeOnlyEmergency:       true,
			Native:                            nativeMetadata,
		}
		if restartArgsErr != nil && restart == nil {
			launch.RestartError = restartArgsErr.Error()
		}
		var emergency *emergencyLaunch
		if restartArgsErr == nil {
			endpointID, err := randomToken()
			if err != nil {
				return 1, err
			}
			emergency = &emergencyLaunch{
				directory:  launchDir,
				token:      token,
				endpointID: endpointID,
				scope:      scope,
			}
			launch.EmergencyInstanceID = endpointID
		}
		if err := os.Remove(handoffPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 1, err
		}
		if err := WritePrivateJSON(launchPath, launch); err != nil {
			return 1, err
		}
		// A launch directory is reused across OMP-only restarts. Never consume
		// a diagnostic marker left by a previous child if clearing it fails.
		observationClear := clearRestartMarker(observationPath)
		onlineClear := clearRestartMarker(onlinePath)
		acceptedClear := clearRestartMarker(acceptedPath)

		currentArgs := args
		if resumeFile != "" {
			currentArgs = restartArgs
		}
		childArgs := make([]string, 0, len(currentArgs)+4)
		if extensionFlag == "-e" {
			childArgs = append(childArgs, extensionFlag, extensionPath)
		} else {
			childArgs = append(childArgs, extensionFlag+"="+extensionPath)
		}
		childArgs = append(childArgs, currentArgs...)
		if resumeFile != "" {
			if restart != nil && restart.ResumeConversation.SessionID != "" {
				childArgs = append(childArgs, "--session-dir="+filepath.Dir(resumeFile), "-r", restart.ResumeConversation.SessionID)
			} else {
				childArgs = append(childArgs, "-r", resumeFile)
			}
		}
		childSettings := map[string]string{
			launchDirectoryEnv: launchDir,
			launchTokenEnv:     token,
		}
		if fresh {
			childSettings[ompConfigFilesEnv] = noAutoResumeOverlay
		}
		childEnv := replaceEnvironment(baseEnv, childSettings)
		childCWD := initialCwd
		if resumeFile != "" {
			childCWD = cwd
		}
		fresh = false
		child, err := superviseChild(executable, childArgs, childCWD, childEnv, signals, inheritedFiles, emergency)
		replacementMismatch := restart != nil && restart.ResumeConversation.SessionID != "" &&
			pendingReplacement.saw("replacement-failed")
		if pendingReplacement.id.OperationID != "" {
			online := onlineClear && readRestartMarker(onlinePath) == pendingReplacement.id
			if !online && !replacementMismatch && !pendingReplacement.saw("replacement-online") {
				if !pendingReplacement.observeChildFailure("replacement-failed", child, err) {
					pendingReplacement.observe("replacement-exited", "", &child.code, 0)
				}
			}
			pendingReplacement = restartObserver{}
		}
		var observer restartObserver
		if observationClear {
			observer = restartObserver{
				scope: scope,
				id:    readRestartMarker(observationPath),
			}
			if observer.saw("shutdown-rejected", "restart-suppressed") {
				observer = restartObserver{}
			}
		}
		if child.emergency != nil {
			observer = child.emergency.observer(scope)
		}
		childFailed := child.emergency == nil && observer.observeChildFailure("original-child-failed", child, err)
		if err != nil {
			return 1, err
		}
		// Reap first: registrations are eligible for cleanup only after cmd.Wait completes.
		if !child.reaped {
			return 1, errors.New("OMP child completion was not verified")
		}
		terminalHangup := child.signal == syscall.SIGHUP
		cleanExit := child.signal == 0 && child.code == 0
		var accepted acceptedRestart
		if acceptedClear && child.emergency == nil && (cleanExit || terminalHangup) {
			accepted = readAcceptedRestart(acceptedPath, token, scope, child.pid)
		}
		if err := cleanupLaunchRegistrations(launchDir, token, scope, child.pid); err != nil {
			if !childFailed {
				observer.observe("original-child-failed", "registration-cleanup", &child.code, 0)
			}
			return 1, err
		}
		if replacementMismatch {
			return 1, errors.New("OMP did not reopen the requested restart conversation")
		}
		if child.emergency == nil && !cleanExit {
			if terminalHangup {
				publishRestartExit(scope, accepted)
			}
			return child.code, nil
		}
		var handoff handoffRecord
		if child.emergency != nil {
			restart = child.emergency.restartRecord()
			session := child.emergency.recovery.session
			current, err := session.recovery()
			if err != nil || current != child.emergency.recovery {
				observer.observe("handoff-invalid", "emergency-recovery-changed", &child.code, child.signal)
				return 1, errors.New("emergency recovery changed after interruption; refusing to resume")
			}
			handoff = handoffRecord{
				Version:     protocol.Version,
				Token:       token,
				OperationID: restart.OperationID,
				InstanceID:  restart.PreviousInstanceID,
				SessionFile: session.SessionFile,
				CWD:         session.CWD,
			}
		} else {
			handoff, err = readHandoff(handoffPath, token)
			if errors.Is(err, fs.ErrNotExist) {
				if accepted.OperationID == "" {
					observer.observe("handoff-invalid", "handoff-missing", &child.code, 0)
				}
				publishRestartExit(scope, accepted)
				return 0, nil
			}
			if err != nil {
				observer.observe("handoff-invalid", "handoff-read", &child.code, 0)
				return 1, err
			}
			if handoff.Emergency {
				return 0, nil // A revoked grace handoff cannot act as an ordinary restart.
			}
		}
		if restartArgsErr != nil && handoff.ResumeSessionID == "" {
			observer.observe("handoff-invalid", "restart-arguments", &child.code, 0)
			return 0, nil
		}
		if handoff.FreshLaunch != nil {
			if err := validateFreshLaunchHandoff(handoff, child); err != nil {
				return 1, err
			}
			// An explicit fresh launch wins over restart; clear the old
			// launch directory before exec, whose success skips Go defers.
			if err := os.RemoveAll(launchDir); err != nil {
				return 1, fmt.Errorf("consume fresh-launch handoff: %w", err)
			}
			if recoveryFile != "" {
				if err := os.Remove(recoveryFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return 1, fmt.Errorf("retire preceding restart recovery record: %w", err)
				}
				recoveryFile = ""
			}
			select {
			case received := <-signals:
				return 128 + int(received.(syscall.Signal)), nil
			default:
			}
			return 1, fmt.Errorf("Cannot start fresh ompi session: %w", execFreshLaunch(*handoff.FreshLaunch, scope, executable, childCWD, cwd))
		}
		if err := validateHandoff(handoff); err != nil {
			observer.observe("handoff-invalid", "handoff-metadata", &child.code, 0)
			return 1, err
		}
		if child.emergency == nil {
			restart = &restartRecord{
				OperationID:        handoff.OperationID,
				PreviousInstanceID: handoff.InstanceID,
			}
			observer = observeRestart(scope, *restart)
		}
		if child.emergency != nil {
			// Only the supervisor's verified witness can select an emergency resume.
			// This launcher stays alive, so discard the original arguments here.
			handoff.ResumeSessionID = restart.EmergencySessionID
			restartArgs = []string{}
			builtinFlags = []string{}
			baseEnv = replaceEnvironment(baseEnv, map[string]string{"OMP_PROFILE": scope.Profile})
		}
		nextArgs := restartArgs
		if handoff.ResumeSessionID != "" {
			nextArgs = []string{}
			restart.ResumeConversation = restartConversation{
				SessionID: handoff.ResumeSessionID, SessionFile: handoff.SessionFile, CWD: handoff.CWD,
			}
		}
		if err := validateSessionAndCWD(handoff.SessionFile, handoff.CWD); err != nil {
			observer.observe("handoff-invalid", "handoff-session", &child.code, 0)
			return 1, err
		}
		observer.observe("handoff-validated", "", &child.code, 0)
		nextRecoveryFile, recoveryError := preserveRestartRecovery(scope, restoreID, nextArgs, handoff)
		if recoveryError != nil && recoveryFile != "" {
			observer.observe("replacement-failed", "recovery-preserve", nil, 0)
			return 1, fmt.Errorf("preserve next restart recovery record: %w", recoveryError)
		}
		if recoveryFile != "" && recoveryFile != nextRecoveryFile {
			if err := os.Remove(recoveryFile); err != nil && !errors.Is(err, fs.ErrNotExist) {
				observer.observe("replacement-failed", "recovery-retire", nil, 0)
				return 1, fmt.Errorf("retire preceding restart recovery record: %w", err)
			}
		}
		recoveryFile = nextRecoveryFile
		if recoveryError != nil {
			fmt.Fprintf(os.Stderr, "Exact restart recovery unavailable: %v\n", recoveryError)
		} else {
			fmt.Fprintf(os.Stderr, "If replacement startup fails, recover explicitly with:\n  ompi control recover %s\n", shellQuote(recoveryFile))
		}
		if err := os.Remove(handoffPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
			observer.observe("replacement-failed", "handoff-consume", nil, 0)
			return 1, err
		}
		cwd = handoff.CWD
		resumeFile = handoff.SessionFile
		observer.observe("replacement-starting", "", nil, 0)
		if handoff.RestartWrapper {
			select {
			case received := <-signals:
				observer.observe("replacement-failed", "interrupted", nil, received.(syscall.Signal))
				return 128 + int(received.(syscall.Signal)), nil
			default:
			}
			if !canRestartWrapper {
				observer.observe("replacement-failed", "wrapper-unavailable", nil, 0)
				return 1, fmt.Errorf("cannot restart the native wrapper: installed executable is unavailable or unusable: %s", wrapperExecutable)
			}
			if err := execWrapperReplacement(launchDir, wrapperExecutable, scope, nextArgs, cwd, resumeFile, restart, restoreID, restoreLock, handoff.NativeTarget); err != nil {
				observer.observe("replacement-failed", "wrapper-exec", nil, 0)
				return 1, err
			}
			observer.observe("replacement-failed", "wrapper-exec", nil, 0)
			return 1, errors.New("native wrapper replacement returned without executing")
		}
		pendingReplacement = observer
	}
}

func runPassthrough(args []string) (int, error) {
	executable := os.Getenv(ompExecutableEnv)
	if executable == "" {
		executable = "omp"
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(signals)
	result, err := runChild(executable, args, "", os.Environ(), signals, nil)
	return result.code, err
}

func isInteractiveLaunch(args []string) bool {
	positional := ""
	literal := false
	interactive := true
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if literal {
			continue
		}
		if arg == "--" {
			literal = true
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			if positional == "" {
				positional = arg
			}
			continue
		}
		name, _, hasInline := splitFlag(arg)
		if name == "--print" || name == "-p" || name == "--print-thoughts" ||
			name == "--version" || name == "-v" || name == "--help" || name == "-h" ||
			name == "--mode" || name == "--no-extensions" {
			interactive = false
		}
		kind := flagValueKind(name)
		if !hasInline && i+1 < len(args) && (kind == valueRequired || kind == valueOptional || kind == valuePlan) {
			if kind == valueRequired || !strings.HasPrefix(args[i+1], "-") {
				i++
			}
		}
	}
	return interactive && !isStandardSubcommand(positional)
}

func isStandardSubcommand(value string) bool {
	switch value {
	case "launch", "help", "acp", "auth-broker", "auth-gateway", "agents", "bench", "browser-relay", "cleanse", "collab", "commit", "completions", "__complete", "compress", "config", "dry-balance", "find", "gc", "grep", "gallery", "git", "grievances", "images", "img", "if-bench", "install", "join", "login", "models", "plugin", "plugins", "predict", "ps", "say", "clip", "play", "share", "setup", "shell", "read", "render", "skill", "skills", "ssh", "stats", "stream", "update", "usage", "tiny-models", "token", "toks", "ttsr", "worktree", "wt", "search", "q", "web-search":
		return true
	default:
		return false
	}
}

var (
	stdinIsTerminal  = func() bool { return fileIsTerminal(os.Stdin) }
	stdoutIsTerminal = func() bool { return fileIsTerminal(os.Stdout) }
)

func fileIsTerminal(file *os.File) bool {
	var state syscall.Termios
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, file.Fd(), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&state)))
	return errno == 0
}

func ensureWorkingDirectory(cwd string) error {
	info, err := os.Stat(cwd)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("working directory is not a directory: %s", cwd)
	}
	return nil
}

func randomToken() (string, error) {
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate launch token: %w", err)
	}
	return hex.EncodeToString(bytes), nil
}

func replaceEnvironment(env []string, updates map[string]string) []string {
	result := make([]string, 0, len(env)+len(updates))
	for _, entry := range env {
		key, _, ok := strings.Cut(entry, "=")
		if !ok {
			result = append(result, entry)
			continue
		}
		if _, replace := updates[key]; !replace {
			result = append(result, entry)
		}
	}
	for key, value := range updates {
		result = append(result, key+"="+value)
	}
	return result
}

type childResult struct {
	code      int
	signal    syscall.Signal
	pid       int
	reaped    bool // True only after cmd.Wait completed; early runner errors leave it false.
	emergency *emergencyOperation
}

func runChild(executable string, args []string, cwd string, env []string, signals <-chan os.Signal, inheritedFiles []*os.File) (childResult, error) {
	return superviseChild(executable, args, cwd, env, signals, inheritedFiles, nil)
}

func superviseChild(executable string, args []string, cwd string, env []string, signals <-chan os.Signal, inheritedFiles []*os.File, emergency *emergencyLaunch) (childResult, error) {
	cmd := exec.Command(executable, args...)
	cmd.Dir = cwd
	cmd.Env = env
	cmd.ExtraFiles = inheritedFiles
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	var supervisor *emergencySupervisor
	var requests <-chan emergencyRequest
	var deadline <-chan time.Time
	if emergency != nil {
		var err error
		supervisor, err = newEmergencySupervisor(*emergency)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Emergency restart unavailable: %v\n", err)
		} else {
			defer supervisor.close()
			requests = supervisor.endpoint.requests
		}
	}
	if err := cmd.Start(); err != nil {
		return childResult{code: 1}, err
	}
	if supervisor != nil {
		go supervisor.endpoint.serve()
	}
	childPID := cmd.Process.Pid
	childDone := make(chan error, 1)
	go func() { childDone <- cmd.Wait() }()
	for {
		select {
		case incoming := <-requests:
			if accepted := supervisor.admit(childPID, incoming, signals); accepted != nil {
				deadline = accepted
			}
		case <-deadline:
			deadline = supervisor.expire(cmd.Process, signals)
		case err := <-childDone:
			select {
			case received := <-signals:
				supervisor.reject("interrupted")
				return childResult{
					code: 128 + int(received.(syscall.Signal)), signal: received.(syscall.Signal), pid: childPID, reaped: true,
				}, nil
			default:
			}
			if err == nil {
				return childResult{pid: childPID, reaped: true, emergency: supervisor.completed(0)}, nil
			}
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
					result := childResult{
						code: 128 + int(status.Signal()), signal: status.Signal(), pid: childPID, reaped: true,
						emergency: supervisor.completed(status.Signal()),
					}
					return result, nil
				}
				supervisor.reject("emergency-child-exited")
				return childResult{code: exitErr.ExitCode(), pid: childPID, reaped: true}, nil
			}
			supervisor.reject("emergency-child-wait")
			return childResult{code: 1, pid: childPID, reaped: true}, err
		case received := <-signals:
			supervisor.reject("interrupted")
			signal := received.(syscall.Signal)
			if err := cmd.Process.Signal(signal); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return childResult{code: 1, pid: childPID}, err
			}
			waitErr := <-childDone
			if waitErr != nil {
				var exitErr *exec.ExitError
				if !errors.As(waitErr, &exitErr) {
					return childResult{code: 1, pid: childPID}, waitErr
				}
			}
			return childResult{code: 128 + int(signal), signal: signal, pid: childPID, reaped: true}, nil
		}
	}
}

func validateHandoff(handoff handoffRecord) error {
	action := "restart"
	if handoff.RestartWrapper {
		action = "restart-wrapper"
	}
	request := protocol.Request{
		Version: handoff.Version, InstanceID: handoff.InstanceID,
		RequestID: handoff.OperationID, Action: action, NativeTarget: handoff.NativeTarget,
	}
	if protocol.ValidateRequest(request) != nil || !filepath.IsAbs(handoff.SessionFile) || !filepath.IsAbs(handoff.CWD) ||
		(handoff.ResumeSessionID != "" && (!handoff.RestartWrapper || handoff.Emergency)) {
		return errors.New("invalid restart handoff; refusing to resume")
	}
	return nil
}

func readHandoff(path, token string) (handoffRecord, error) {
	var handoff handoffRecord
	info, err := os.Lstat(path)
	if err != nil {
		return handoff, err
	}
	if info.Size() > 16*1024 {
		return handoff, errors.New("restart handoff exceeds the size limit")
	}
	if err := ReadPrivateJSON(path, &handoff); err != nil {
		return handoff, err
	}
	if handoff.Token != token {
		return handoff, errors.New("restart handoff token does not match this launch")
	}
	return handoff, nil
}

func validToken(token string) bool {
	if len(token) != 32 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil && strings.ToLower(token) == token
}

func validateSessionAndCWD(sessionFile, cwd string) error {
	sessionInfo, err := os.Stat(sessionFile)
	if err != nil {
		return err
	}
	if !sessionInfo.Mode().IsRegular() {
		return errors.New("restart handoff session is not a regular file")
	}
	cwdInfo, err := os.Stat(cwd)
	if err != nil {
		return err
	}
	if !cwdInfo.IsDir() {
		return errors.New("restart handoff working directory is not a directory")
	}
	return nil
}

func isReservedCommand(args []string) bool {
	args = withoutProfileOptions(args)
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "extensions", "list", "remove", "uninstall", "marketplace", "discover", "upgrade", "enable", "disable":
	default:
		return false
	}
	if len(args) == 1 {
		return true
	}
	if args[0] == "marketplace" {
		switch args[1] {
		case "add", "remove", "rm", "update", "list":
			return true
		}
	}
	for _, arg := range args[1:] {
		if !strings.HasPrefix(arg, "-") && strings.Contains(arg, "@") {
			return true
		}
	}
	return false
}

func withoutProfileOptions(args []string) []string {
	var stripped []string
	start := 0
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			break
		}
		name, _, hasInline := splitFlag(arg)
		if name == "--profile" || name == "--alias" {
			if stripped == nil {
				stripped = make([]string, 0, len(args))
			}
			stripped = append(stripped, args[start:index]...)
			if !hasInline && index+1 < len(args) {
				index++
			}
			start = index + 1
			continue
		}
		if hasInline || index+1 == len(args) {
			continue
		}
		kind := flagValueKind(name)
		next := args[index+1]
		if kind == valueRequired || (kind == valueOptional || kind == valuePlan || kind == valueUnknown) && !strings.HasPrefix(next, "-") {
			index++
		}
	}
	if stripped == nil {
		return args
	}
	return append(stripped, args[start:]...)
}
