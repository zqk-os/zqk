package mcp

import (
	"errors"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestResolveDoctorProbeError(t *testing.T) {
	epipeErr := syscall.EPIPE

	tests := []struct {
		name         string
		writeErr     error
		rr           doctorProbeReadResult
		wantContains string
		wantNil      bool
	}{
		{
			name:     "prefers_non_json_pollution_over_epipe",
			writeErr: epipeErr,
			rr: doctorProbeReadResult{
				hasDiagnostic: true,
				err:           classifyMalformedStdioLine([]byte("DEBUG banner breaking stdio")),
			},
			wantContains: "non-JSON stdout pollution",
		},
		{
			name:     "prefers_interleaved_json_over_epipe",
			writeErr: epipeErr,
			rr: doctorProbeReadResult{
				hasDiagnostic: true,
				err:           classifyMalformedStdioLine([]byte(`{"jsonrpc":"2.0","id":1}{"jsonrpc":"2.0","id":2}`)),
			},
			wantContains: "interleaved JSON-RPC frames",
		},
		{
			name:     "prefers_partial_handshake_drop_over_epipe",
			writeErr: epipeErr,
			rr: doctorProbeReadResult{
				gotInit: true,
				err:     errors.New("server closed stdio before completing handshake (init=true tools=false)"),
			},
			wantContains: "closed stdio",
		},
		{
			name:     "returns_write_error_when_stdout_empty",
			writeErr: epipeErr,
			rr: doctorProbeReadResult{
				err: errors.New("server closed stdio before completing handshake (init=false tools=false)"),
			},
			wantContains: "write pipelined requests: broken pipe",
		},
		{
			name:     "returns_write_error_when_stdout_had_no_error",
			writeErr: epipeErr,
			rr: doctorProbeReadResult{
				gotInit:  true,
				gotTools: true,
			},
			wantContains: "write pipelined requests: broken pipe",
		},
		{
			name:     "returns_nil_on_clean_handshake",
			writeErr: nil,
			rr: doctorProbeReadResult{
				gotInit:  true,
				gotTools: true,
			},
			wantNil: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveDoctorProbeError(tc.writeErr, tc.rr)
			if tc.wantNil {
				assert.NoError(t, got)
				return
			}
			require.Error(t, got)
			assert.Contains(t, got.Error(), tc.wantContains)
		})
	}
}
