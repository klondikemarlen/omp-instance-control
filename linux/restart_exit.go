package linux

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/klondikemarlen/omp-instance-control/protocol"
)

const (
	restartExitIntentFilename = "restart-exit-intent.json"
	restartExitDirectory      = "restart-exits-v1"
	restartExitTTL            = 24 * time.Hour
)

// Include our atomic writer's temp files so an interrupted write does not accumulate.
var restartExitFilename = regexp.MustCompile(`^[a-f0-9]{32}-[a-f0-9]{64}\.json(\.[0-9]+\.[a-f0-9]{32}\.tmp)?$`)

// recordRestartExitIntent in restart-diagnostics.js writes this launch-local marker.
type restartExitIntent struct {
	launchRegistration
	OperationID string `json:"operationId"`
}

func readRestartExitIntent(path, token string, scope protocol.Scope, childPID int) restartExitIntent {
	var intent restartExitIntent
	if !readRestartJSON(path, &intent) || intent.Token != token || intent.Scope != scope.ID || intent.PID != childPID {
		return restartExitIntent{}
	}
	if !validRestartExitIdentity(intent.Version, intent.InstanceID, intent.OperationID) {
		return restartExitIntent{}
	}

	// The intent must name an adapter binding registered by this exact child launch.
	registrationPath := filepath.Join(filepath.Dir(path), launchRegistrationPrefix+intent.InstanceID+launchRegistrationSuffix)
	var registration launchRegistration
	if !readRestartJSON(registrationPath, &registration) || registration != intent.launchRegistration {
		return restartExitIntent{}
	}
	return intent
}

func validRestartExitIdentity(version int, instanceID, operationID string) bool {
	return protocol.ValidateRequest(protocol.Request{
		Version:    version,
		InstanceID: instanceID,
		RequestID:  operationID,
		Action:     "restart",
	}) == nil
}

// Keep the receipt schema, filename, and retention in sync with restartExited in transport.js.
type restartExitReceipt struct {
	Version     int    `json:"version"`
	Scope       string `json:"scope"`
	InstanceID  string `json:"instanceId"`
	OperationID string `json:"operationId"`
}

// The private fixtures in test/linux/transport.test.js and test/omp/restart-exit-command.test.js
// independently encode this filename to exercise the JS reader with launcher-shaped receipts.
func restartExitPath(directory, instanceID, operationID string) string {
	digest := sha256.Sum256([]byte(operationID))
	return filepath.Join(directory, fmt.Sprintf("%s-%x.json", instanceID, digest))
}

// Only the launcher publishes a receipt, after clean reaping and finding no handoff.
func publishRestartExit(scope protocol.Scope, intent restartExitIntent) {
	transport, err := NewTransport(scope)
	if err != nil {
		return
	}
	directory := filepath.Join(transport.directory, restartExitDirectory)
	receipt := restartExitReceipt{
		Version:     protocol.Version,
		Scope:       scope.ID,
		InstanceID:  intent.InstanceID,
		OperationID: intent.OperationID,
	}
	if WritePrivateJSON(restartExitPath(directory, intent.InstanceID, intent.OperationID), receipt) == nil {
		pruneRestartExits(directory, time.Now().Add(-restartExitTTL))
	}
}

func pruneRestartExits(directory string, cutoff time.Time) {
	entries, err := os.ReadDir(directory)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !restartExitFilename.MatchString(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() && !info.ModTime().After(cutoff) {
			_ = os.Remove(filepath.Join(directory, entry.Name()))
		}
	}
}

// RestartExited returns positive, non-consuming evidence for one original and operation.
func (transport *Transport) RestartExited(instanceID, operationID string) bool {
	if !validRestartExitIdentity(protocol.Version, instanceID, operationID) {
		return false
	}
	directory := filepath.Join(transport.directory, restartExitDirectory)
	file := restartExitPath(directory, instanceID, operationID)
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1024 {
		return false
	}
	age := time.Now().UnixMilli() - info.ModTime().UnixMilli()
	if age < 0 || age >= restartExitTTL.Milliseconds() {
		return false
	}

	var receipt map[string]any
	return EnsurePrivateDirectory(directory) == nil && ReadPrivateJSON(file, &receipt) == nil &&
		len(receipt) == 4 && receipt["version"] == float64(protocol.Version) && receipt["scope"] == transport.scope.ID &&
		receipt["instanceId"] == instanceID && receipt["operationId"] == operationID
}
