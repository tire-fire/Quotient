package checks

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand"
	"net"
	"regexp"
	"strings"

	"github.com/jlaffaye/ftp"
)

type Ftp struct {
	Service
	File []FtpFile
}

type FtpFile struct {
	Name  string
	Hash  string
	Regex string
}

func (c Ftp) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		// The same hook covers both the control and passive data sockets.
		conn, err := ftp.Dial(checkAddress(c.Target, c.Port), ftp.DialWithDialFunc(func(network, address string) (net.Conn, error) {
			return dialAttempt(ctx, network, address)
		}))
		if err != nil {
			checkResult.Error = "ftp connection failed"
			checkResult.Debug = err.Error()
			return checkResult
		}
		// nolint:errcheck
		defer conn.Quit()

		var username, password string
		if len(c.CredLists) == 0 {
			username = "anonymous"
			password = "anonymous"
		} else {
			username, password, err = c.getCreds(teamID)
			if err != nil {
				checkResult.Error = "error getting creds"
				checkResult.Debug = err.Error()
				return checkResult
			}
		}
		err = conn.Login(username, password)
		if err != nil {
			checkResult.Error = "ftp login failed"
			checkResult.Debug = "creds used were " + username + ":" + password + " with error " + err.Error()
			return checkResult
		}

		if len(c.File) > 0 {
			file := c.File[rand.Intn(len(c.File))] // #nosec G404 -- non-crypto selection of file to test
			r, err := conn.Retr(file.Name)
			if err != nil {
				checkResult.Error = "failed to retrieve file " + file.Name
				checkResult.Debug = "creds used were " + username + ":" + password
				return checkResult
			}
			defer func() {
				if err := r.Close(); err != nil {
					slog.Error("failed to close ftp reader", "error", err)
				}
			}()
			buf, err := io.ReadAll(r)
			if err != nil {
				checkResult.Error = "failed to read ftp file"
				checkResult.Debug = "tried to read " + file.Name
				return checkResult
			}
			if file.Regex != "" {
				re, err := regexp.Compile(file.Regex)
				if err != nil {
					checkResult.Error = "error compiling regex to match for ftp file"
					checkResult.Debug = err.Error()
					return checkResult
				}
				reFind := re.Find(buf)
				if reFind == nil {
					checkResult.Error = "couldn't find regex in file"
					checkResult.Debug = "couldn't find regex \"" + file.Regex + "\" for " + file.Name
					return checkResult
				}
			} else if file.Hash != "" {
				fileHash, err := StringHash(string(buf))
				if err != nil {
					checkResult.Error = "error calculating file hash"
					checkResult.Debug = err.Error()
					return checkResult
				} else if !strings.EqualFold(fileHash, file.Hash) {
					checkResult.Error = "file hash did not match"
					checkResult.Debug = "file hash " + fileHash + " did not match specified hash " + file.Hash
					return checkResult
				}
			}
		}

		checkResult.Status = true
		checkResult.Debug = "creds used were " + username + ":" + password
		return checkResult
	})
}

func (c *Ftp) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Ftp"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Port == 0 {
		c.Port = 21
	}
	if c.Display == "" {
		c.Display = "ftp"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	for _, f := range c.File {
		if f.Regex != "" && f.Hash != "" {
			return errors.New("can't have both regex and hash for ftp file check")
		}
	}

	return nil
}
