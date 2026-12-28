package checks

import (
	"bytes"
	"context"
	"math/rand/v2"
	"net"
	"regexp"
	"strings"
	"time"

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

func (c WinRM) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		username, password, err := c.getCreds(teamID)
		if err != nil {
			checkResult.Error = "error getting creds"
			checkResult.Debug = err.Error()
			return checkResult
		}

		params := *winrm.DefaultParameters
		params.TransportDecorator = func() winrm.Transporter {
			return winrm.NewClientNTLMWithDial(func(network, addr string) (net.Conn, error) {
				return dialAttempt(ctx, network, addr)
			})
		}

		endpoint := winrm.NewEndpoint(c.Target, c.Port, c.Encrypted, true, nil, nil, nil, time.Duration(c.Timeout)*time.Second)
		client, err := winrm.NewClientWithParameters(endpoint, username, password, &params)
		if err != nil {
			checkResult.Error = "error creating winrm client"
			checkResult.Debug = err.Error()
			return checkResult
		}

		// If any commands specified, run them; otherwise run a simple connectivity test
		var powershellCmd string
		if len(c.Command) > 0 {
			r := c.Command[rand.IntN(len(c.Command))] // #nosec G404 -- non-crypto selection of command to test
			powershellCmd = winrm.Powershell(r.Command)
			bufOut := new(bytes.Buffer)
			bufErr := new(bytes.Buffer)
			_, err = client.RunWithContext(ctx, powershellCmd, bufOut, bufErr)
			output := bufOut.Bytes()
			errString := bufErr.String()
			if err != nil {
				checkResult.Error = "failed with creds " + username + ":" + password
				checkResult.Debug = err.Error()
				return checkResult
			} else if errString != "" {
				checkResult.Error = "command produced an error message"
				checkResult.Debug = "error: " + errString
				return checkResult
			}
			if r.Output != "" {
				if r.UseRegex {
					re := regexp.MustCompile(r.Output)
					if !re.Match(output) {
						checkResult.Error = "command output didn't match regex"
						checkResult.Debug = "command output'" + r.Command + "' didn't match regex '" + r.Output
						return checkResult
					}
				} else {
					if strings.TrimSpace(string(output)) != r.Output {
						checkResult.Error = "command output didn't match string"
						checkResult.Debug = "command output of '" + r.Command + "' didn't match string '" + r.Output
						return checkResult
					}
				}
			}
		} else {
			powershellCmd = winrm.Powershell("hostname")
			bufOut := new(bytes.Buffer)
			bufErr := new(bytes.Buffer)
			_, err = client.RunWithContext(ctx, powershellCmd, bufOut, bufErr)
			if err != nil {
				checkResult.Error = "connection test failed with creds " + username + ":" + password
				checkResult.Debug = err.Error()
				return checkResult
			}
		}
		checkResult.Status = true
		checkResult.Debug = "creds used were " + username + ":" + password
		return checkResult
	})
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
