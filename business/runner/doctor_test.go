package runner

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/rhemvi/hcr/foundation/core"
)

func TestDoctorProtocolCompatibility(t *testing.T) {
	for _, tc := range []struct{ version, protocol, id, want string }{
		{"v0.1.0", RemoteProtocol, "mini", ""},
		{"v0.1.0", "--unsupported", "mini", "incompatible"},
		{"v0.1.0", RemoteProtocol, "different", "different Core session"},
		{"", RemoteProtocol, "mini", "incompatible"},
		{"dev\nspoofed", RemoteProtocol, "mini", "incompatible"},
	} {
		data, err := json.Marshal(DoctorReply{Version: tc.version, Protocol: tc.protocol, CoreID: tc.id})
		if err != nil {
			t.Fatal(err)
		}
		version, err := checkDoctorReply("mini", core.ExecResult{Code: new(int), Stdout: data})
		if tc.want == "" {
			if err != nil || version != tc.version {
				t.Errorf("compatible reply %s: %q, %v", data, version, err)
			}
		} else if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("reply %s: want %q, got %v", data, tc.want, err)
		}
	}
	for _, result := range []core.ExecResult{
		{Code: new(int), Stdout: []byte("hcr dev\n")},
		{Code: new(1), Stderr: []byte("unknown flag: " + DoctorProtocol + "\x1b[m")},
	} {
		_, err := checkDoctorReply("mini", result)
		if err == nil || !strings.Contains(err.Error(), "incompatible") || strings.Contains(err.Error(), "\x1b") {
			t.Errorf("unexpected legacy response diagnostic: %v", err)
		}
	}
}
