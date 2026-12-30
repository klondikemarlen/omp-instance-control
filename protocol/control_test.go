package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestGetScopeMatchesJavaScriptScopeIdentityAndRelativeAgentOverride(t *testing.T) {
	t.Setenv("HOME", "/home/operator")
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_PROFILE", "")
	t.Setenv("PI_CONFIG_DIR", "config")
	t.Setenv("PI_CODING_AGENT_DIR", "relative-agent")

	scope, err := GetScope("", "/work/project")
	if err != nil {
		t.Fatal(err)
	}
	if scope.ConfigRoot != "/home/operator/config" {
		t.Fatalf("ConfigRoot = %q", scope.ConfigRoot)
	}
	if scope.Profile != "default" {
		t.Fatalf("Profile = %q", scope.Profile)
	}
	if scope.AgentDir != "/work/project/relative-agent" {
		t.Fatalf("AgentDir = %q", scope.AgentDir)
	}
	if scope.ID != "8e517bae258116e0" {
		t.Fatalf("scope ID = %q, want JavaScript-compatible hash 8e517bae258116e0", scope.ID)
	}
}

func TestGetScopeSerializationMatchesJavaScriptJSONStringify(t *testing.T) {
	lineSeparator := string(rune(0x2028))
	paragraphSeparator := string(rune(0x2029))
	home := "/home/operator<>&" + lineSeparator + `\u2028`
	cwd := "/work<>&" + lineSeparator + `\u2028`
	agentOverride := "agent<>&/" + paragraphSeparator + `\u2029`

	t.Setenv("HOME", home)
	t.Setenv("OMP_PROFILE", "")
	t.Setenv("PI_PROFILE", "")
	t.Setenv("PI_CONFIG_DIR", "config<>&")
	t.Setenv("PI_CODING_AGENT_DIR", agentOverride)

	scope, err := GetScope("", cwd)
	if err != nil {
		t.Fatal(err)
	}
	expectedJSON := `{"configRoot":"/home/operator<>&` + lineSeparator + `\\u2028/config<>&","profile":"default","agentDir":"/work<>&` + lineSeparator + `\\u2028/agent<>&/` + paragraphSeparator + `\\u2029"}`
	digest := sha256.Sum256([]byte(expectedJSON))
	expectedID := hex.EncodeToString(digest[:])[:16]
	if scope.ID != expectedID {
		t.Fatalf("scope identity = %q, want JavaScript JSON.stringify hash %q", scope.ID, expectedID)
	}
}

func TestGetScopeProfileSelectionAndValidation(t *testing.T) {
	t.Setenv("HOME", "/home/operator")
	t.Setenv("OMP_PROFILE", " work ")
	t.Setenv("PI_PROFILE", "ignored")
	t.Setenv("PI_CONFIG_DIR", "")
	t.Setenv("PI_CODING_AGENT_DIR", "ignored-agent")

	scope, err := GetScope("default", "/workspace")
	if err != nil {
		t.Fatal(err)
	}
	if scope.Profile != "default" || scope.AgentDir != "/workspace/ignored-agent" {
		t.Fatalf("explicit default profile did not select default scope: %#v", scope)
	}

	_, err = GetScope("../other", "/workspace")
	if err == nil {
		t.Fatal("expected path-like profile to fail")
	}
	var protocolError *Error
	if !errors.As(err, &protocolError) || protocolError.Code != "INVALID_PROFILE" {
		t.Fatalf("unexpected profile error: %v", err)
	}
}

func TestCreateAndValidateRequests(t *testing.T) {
	instanceID := strings.Repeat("a", 32)
	request, err := CreateRequest(instanceID, "restart")
	if err != nil {
		t.Fatal(err)
	}
	if request.Version != Version || request.InstanceID != instanceID || request.Action != "restart" || len(request.RequestID) != 36 {
		t.Fatalf("unexpected request: %#v", request)
	}
	if err := ValidateRequest(Request{Version: Version, InstanceID: instanceID, RequestID: strings.Repeat("😀", 65), Action: "status"}); err == nil {
		t.Fatal("expected UTF-16-bounded request identifier to fail")
	}
	if err := ValidateRequest(Request{Version: Version, InstanceID: instanceID, RequestID: "r", Action: "reload"}); err == nil {
		t.Fatal("resource-only reload must remain unsupported")
	}
	if err := ValidateRequest(Request{
		Version: Version, InstanceID: instanceID, RequestID: "automatic",
		Action: "restart-wrapper",
		NativeTarget: &NativeTarget{
			Device: "8", Inode: "19", Size: "0", ModifiedNs: "-1",
		},
	}); err != nil {
		t.Fatalf("valid native target was rejected: %v", err)
	}
	for _, target := range []*NativeTarget{
		{Device: "+1", Inode: "19", Size: "20", ModifiedNs: "0"},
		{Device: "8", Inode: "019", Size: "20", ModifiedNs: "0"},
		{Device: "8", Inode: "19", Size: "-1", ModifiedNs: "0"},
		{Device: "8", Inode: "19", Size: "20", ModifiedNs: "+1"},
		{Device: "18446744073709551616", Inode: "19", Size: "20", ModifiedNs: "0"},
		{Device: "8", Inode: "19", Size: "20", ModifiedNs: "9223372036854775808"},
	} {
		if err := ValidateRequest(Request{
			Version: Version, InstanceID: instanceID, RequestID: "automatic",
			Action: "restart-wrapper", NativeTarget: target,
		}); err == nil {
			t.Errorf("invalid native target was accepted: %#v", target)
		}
	}
	if err := ValidateRequest(Request{
		Version: Version, InstanceID: instanceID, RequestID: "manual",
		Action: "restart", NativeTarget: &NativeTarget{
			Device: "8", Inode: "19", Size: "20", ModifiedNs: "0",
		},
	}); err == nil {
		t.Fatal("manual restart accepted an automatic native target")
	}
}

func TestRequestConversationGuardRequiresCompleteMutationBinding(t *testing.T) {
	request, err := CreateRequest(strings.Repeat("a", 32), "restart-now")
	if err != nil {
		t.Fatal(err)
	}
	request.ExpectedSessionID = strings.Repeat("😀", 64)
	request.Conversation = strings.Repeat("b", 32)
	if err := ValidateRequest(request); err != nil {
		t.Fatalf("valid guard was rejected: %v", err)
	}

	for _, guard := range []struct {
		action, sessionID, conversation string
	}{
		{"restart-now", "", request.Conversation},
		{"restart-now", request.ExpectedSessionID, ""},
		{"restart-now", request.ExpectedSessionID + "a", request.Conversation},
		{"restart-now", "session", strings.Repeat("B", 32)},
		{"status", "session", request.Conversation},
	} {
		invalid := request
		invalid.Action, invalid.ExpectedSessionID, invalid.Conversation = guard.action, guard.sessionID, guard.conversation
		if err := ValidateRequest(invalid); err == nil {
			t.Errorf("accepted invalid conversation guard: %+v", guard)
		}
	}
}

func TestMessageRequestRejectsInvalidDeliveryAndOversizedText(t *testing.T) {
	instanceID := strings.Repeat("a", 32)
	for _, invalid := range []Request{
		{Version: Version, InstanceID: instanceID, RequestID: "x", Action: "send", Message: &Message{Text: "hi", Delivery: "invalid"}},
		{Version: Version, InstanceID: instanceID, RequestID: "x", Action: "send", Message: &Message{Text: strings.Repeat("é", 8193), Delivery: "steer"}},
		{Version: Version, InstanceID: instanceID, RequestID: "x", Action: "restart", Message: &Message{Text: "leak", Delivery: "steer"}},
	} {
		if err := ValidateRequest(invalid); err == nil {
			t.Errorf("invalid request accepted: %#v", invalid)
		}
	}
}

func TestValidateResponseRequiresCorrelatedStructuredAcknowledgement(t *testing.T) {
	request := Request{Version: Version, InstanceID: strings.Repeat("b", 32), RequestID: "request-1", Action: "restart"}
	valid := Response{Version: Version, InstanceID: request.InstanceID, RequestID: request.RequestID, OK: true, Data: &Data{State: "accepted"}}
	if err := ValidateResponse(valid, request); err != nil {
		t.Fatal(err)
	}

	wrongInstance := valid
	wrongInstance.InstanceID = strings.Repeat("c", 32)
	if err := ValidateResponse(wrongInstance, request); err == nil {
		t.Fatal("expected wrong instance acknowledgement to fail")
	}
	missingData := valid
	missingData.Data = nil
	if err := ValidateResponse(missingData, request); err == nil {
		t.Fatal("expected unstructured success acknowledgement to fail")
	}
	rejection := Response{Version: Version, InstanceID: request.InstanceID, RequestID: request.RequestID, Error: &Error{Code: "NOT_READY", Message: "Not ready"}}
	if err := ValidateResponse(rejection, request); err != nil {
		t.Fatalf("correlated rejection is valid protocol: %v", err)
	}
}

func TestGetScopeUsesHomeAndProfileAgentBoundaries(t *testing.T) {
	t.Setenv("HOME", "/home/operator")
	t.Setenv("PI_CONFIG_DIR", "/srv/omp-config")
	t.Setenv("PI_CODING_AGENT_DIR", "relative-agent")

	first, err := GetScope("work", "/one")
	if err != nil {
		t.Fatal(err)
	}
	second, err := GetScope("work", "/two")
	if err != nil {
		t.Fatal(err)
	}
	if first.AgentDir != "/srv/omp-config/profiles/work/agent" || first.AgentDir != second.AgentDir {
		t.Fatalf("named profile incorrectly used the default agent override: %#v %#v", first, second)
	}
	if first.ConfigRoot != "/srv/omp-config" || first.ID != second.ID {
		t.Fatalf("profile scopes should be independent of process cwd: %#v %#v", first, second)
	}

}
func TestDataPreservesUnknownWireFields(t *testing.T) {
	encoded := []byte(`{"instanceId":"replacement","extra":"preserved"}`)
	var data Data
	if err := json.Unmarshal(encoded, &data); err != nil {
		t.Fatal(err)
	}
	roundTrip, err := json.Marshal(&data)
	if err != nil {
		t.Fatal(err)
	}
	if string(roundTrip) != string(encoded) {
		t.Fatalf("raw status payload changed: %s", roundTrip)
	}
}

func TestDataPreservesOptionalSessionTitle(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		title   string
	}{
		{
			name:    "named",
			payload: `{"state":"running","sessionTitle":"Review\npayments"}`,
			title:   "Review\npayments",
		},
		{
			name:    "untitled",
			payload: `{"state":"running","sessionTitle":null}`,
		},
		{
			name:    "older receiver",
			payload: `{"state":"running"}`,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			var data Data
			if err := json.Unmarshal([]byte(test.payload), &data); err != nil {
				t.Fatal(err)
			}
			if test.title == "" {
				if data.SessionTitle != nil {
					t.Fatalf("decoded session title = %q, want nil", *data.SessionTitle)
				}
			} else if data.SessionTitle == nil || *data.SessionTitle != test.title {
				t.Fatalf("session title %q was not decoded from %s", test.title, test.payload)
			}

			roundTrip, err := json.Marshal(&data)
			if err != nil {
				t.Fatal(err)
			}
			if string(roundTrip) != test.payload {
				t.Fatalf("round-trip payload = %s, want %s", roundTrip, test.payload)
			}
		})
	}
}
