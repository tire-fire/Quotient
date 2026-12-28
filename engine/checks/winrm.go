package checks

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"math/rand"
	"regexp"
	"time"

	"github.com/google/uuid"
	"github.com/masterzen/winrm"
)

type WinRM struct {
	Service
	Encrypted   bool
	BadAttempts int
	Command     []winCommandData
}

type winCommandData struct {
	UseRegex bool `toml:",omitempty"`
	Command  string
	Output   string
}

func (c WinRM) Run(teamID uint, teamIdentifier string, roundID uint, resultsChan chan Result) {
	definition := func(teamID uint, teamIdentifier string, checkResult Result, response chan Result) {
		username, password, err := c.getCreds(teamID)
		if err != nil {
			checkResult.Error = "error getting creds"
			checkResult.Debug = err.Error()
			response <- checkResult
			return
		}

		params := *winrm.DefaultParameters
		params.TransportDecorator = func() winrm.Transporter {
			return &winrm.ClientNTLM{}
		}

		// Run bad attempts if specified
		for range c.BadAttempts {
			endpoint := winrm.NewEndpoint(c.Target, c.Port, c.Encrypted, true, nil, nil, nil, time.Duration(c.Timeout)*time.Second)
			if _, err := winrm.NewClientWithParameters(endpoint, username, uuid.New().String(), &params); err != nil {
				slog.Error("failed bad winrm attempt", "error", err)
			}
		}

		// Log in to WinRM
		endpoint := winrm.NewEndpoint(c.Target, c.Port, c.Encrypted, true, nil, nil, nil, time.Duration(c.Timeout)*time.Second)
		client, err := winrm.NewClientWithParameters(endpoint, username, password, &params)
		if err != nil {
			checkResult.Error = "error creating winrm client"
			checkResult.Debug = err.Error()
			response <- checkResult
			return
		}

		if len(c.Command) > 0 {
			r := c.Command[rand.Intn(len(c.Command))] // #nosec G404 -- non-crypto selection of command to test
			var bufOut, bufErr bytes.Buffer
			stdout := io.Discard
			if r.Output != "" {
				stdout = &bufOut
			}
			_, err = client.RunWithContext(context.TODO(), winrm.Powershell(r.Command), stdout, &bufErr)
			if err != nil {
				checkResult.Error = "failed with creds " + username + ":" + password
				checkResult.Debug = err.Error()
				response <- checkResult
				return
			} else if bufErr.Len() > 0 {
				checkResult.Error = "command produced an error message"
				checkResult.Debug = "error: " + bufErr.String()
				response <- checkResult
				return
			}
			if r.Output != "" {
				if r.UseRegex {
					re := regexp.MustCompile(r.Output)
					if !re.Match(bufOut.Bytes()) {
						checkResult.Error = "command output didn't match regex"
						checkResult.Debug = "command output'" + r.Command + "' didn't match regex '" + r.Output
						response <- checkResult
						return
					}
				} else {
					if !bytes.Equal(bytes.TrimSpace(bufOut.Bytes()), []byte(r.Output)) {
						checkResult.Error = "command output didn't match string"
						checkResult.Debug = "command output of '" + r.Command + "' didn't match string '" + r.Output
						response <- checkResult
						return
					}
				}
			}
		} else {
			_, err = client.RunWithContext(context.TODO(), winrm.Powershell("hostname"), io.Discard, io.Discard)
			if err != nil {
				checkResult.Error = "connection test failed with creds " + username + ":" + password
				checkResult.Debug = err.Error()
				response <- checkResult
				return
			}
		}
		checkResult.Status = true
		checkResult.Debug = "creds used were " + username + ":" + password
		response <- checkResult
	}

	c.Service.Run(teamID, teamIdentifier, roundID, resultsChan, definition)
}

func (c *WinRM) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "WinRM"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Display == "" {
		c.Display = "winrm"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	if c.Port == 0 {
		if c.Encrypted {
			c.Port = 443
		} else {
			c.Port = 80
		}
	}
	for _, r := range c.Command {
		if r.UseRegex {
			regexp.MustCompile(r.Output)
		}
	}
	return nil
}
