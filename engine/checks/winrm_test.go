package checks

import (
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWinRMOutputHandling(t *testing.T) {
	const (
		shell    = "http://schemas.microsoft.com/wbem/wsman/1/windows/shell"
		transfer = "http://schemas.xmlsoap.org/ws/2004/09/transfer"
		envelope = `<s:Envelope xmlns:s="http://www.w3.org/2003/05/soap-envelope" xmlns:a="http://schemas.xmlsoap.org/ws/2004/08/addressing" xmlns:w="http://schemas.dmtf.org/wbem/wsman/1/wsman.xsd" xmlns:rsp="` + shell + `">`
	)
	for _, tt := range []struct {
		name        string
		commands    []winCommandData
		stderr      bool
		failReceive bool
		wantError   string
		wantDebug   string
	}{
		{name: "connectivity ignores both streams and exit code", stderr: true},
		{name: "command without expectation ignores stdout and exit code", commands: []winCommandData{{Command: "hostname"}}},
		{
			name:      "command without expectation still reports stderr",
			commands:  []winCommandData{{Command: "hostname"}},
			stderr:    true,
			wantError: "command produced an error message",
			wantDebug: "error: first second",
		},
		{
			name:        "receive failure takes precedence over stderr",
			commands:    []winCommandData{{Command: "hostname"}},
			stderr:      true,
			failReceive: true,
			wantError:   "failed with creds user:password",
			wantDebug:   "invalid content type",
		},
		{
			name:     "literal comparison trims combined stdout",
			commands: []winCommandData{{Command: "hostname", Output: "node-01"}},
		},
		{
			name:     "regex sees untrimmed combined stdout",
			commands: []winCommandData{{Command: "hostname", Output: `^\x{00a0}node-01\r\n$`, UseRegex: true}},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var receives atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Header struct{ Action string }
				}
				if err := xml.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode WinRM request: %v", err)
					http.Error(w, "invalid request", http.StatusBadRequest)
					return
				}
				var reply string
				switch request.Header.Action {
				case transfer + "/Create":
					reply = `<s:Body><w:Selector Name="ShellId">shell-id</w:Selector></s:Body>`
				case shell + "/Command":
					reply = `<s:Header><a:Action>` + shell + `/CommandResponse</a:Action></s:Header><s:Body><rsp:CommandId>command-id</rsp:CommandId></s:Body>`
				case shell + "/Receive":
					stdout, stderr, state := "\u00a0node-", "first ", ""
					if receives.Add(1) > 1 {
						if tt.failReceive {
							http.Error(w, "receive failed", http.StatusServiceUnavailable)
							return
						}
						stdout, stderr = "01\r\n", "second"
						state = `<rsp:CommandState State="` + shell + `/CommandState/Done"><rsp:ExitCode>7</rsp:ExitCode></rsp:CommandState>`
					}
					if !tt.stderr {
						stderr = ""
					}
					reply = fmt.Sprintf(`<s:Body><rsp:ReceiveResponse><rsp:Stream Name="stdout">%s</rsp:Stream><rsp:Stream Name="stderr">%s</rsp:Stream>%s</rsp:ReceiveResponse></s:Body>`,
						base64.StdEncoding.EncodeToString([]byte(stdout)), base64.StdEncoding.EncodeToString([]byte(stderr)), state)
				case shell + "/Signal", transfer + "/Delete":
					reply = `<s:Body/>`
				default:
					t.Errorf("unexpected WinRM action: %q", request.Header.Action)
					http.Error(w, "unexpected action", http.StatusBadRequest)
					return
				}
				w.Header().Set("Content-Type", "application/soap+xml")
				_, _ = fmt.Fprint(w, envelope, reply, "</s:Envelope>")
			}))
			t.Cleanup(server.Close)

			addr := server.Listener.Addr().(*net.TCPAddr)
			check := WinRM{
				Service: Service{
					Target: addr.IP.String(), Port: addr.Port, Timeout: 2,
					TaskCredentials: []TaskCredential{{Username: "user", Password: "password"}},
				},
				Command: tt.commands,
			}
			results := make(chan Result, 1)
			check.Run(1, "01", 1, results)
			result := <-results
			assert.Equal(t, tt.wantError, result.Error)
			assert.Equal(t, tt.wantError == "", result.Status)
			if tt.wantDebug != "" {
				assert.Contains(t, result.Debug, tt.wantDebug)
			}
		})
	}
}
