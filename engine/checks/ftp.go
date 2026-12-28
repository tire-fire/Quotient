package checks

import (
	"errors"
	"log/slog"
	"math/rand"
	"strconv"
	"strings"
	"time"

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

func (c Ftp) Run(teamID uint, teamIdentifier string, roundID uint, resultsChan chan Result) {
	definition := func(teamID uint, teamIdentifier string, checkResult Result, response chan Result) {
		conn, err := ftp.Dial(c.Target+":"+strconv.Itoa(c.Port), ftp.DialWithTimeout(time.Duration(c.Timeout)*time.Second))
		if err != nil {
			checkResult.Error = "ftp connection failed"
			checkResult.Debug = err.Error()
			response <- checkResult
			return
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
				response <- checkResult
				return
			}
		}
		err = conn.Login(username, password)
		if err != nil {
			checkResult.Error = "ftp login failed"
			checkResult.Debug = "creds used were " + username + ":" + password + " with error " + err.Error()
			response <- checkResult
			return
		}

		if len(c.File) > 0 {
			file := c.File[rand.Intn(len(c.File))] // #nosec G404 -- non-crypto selection of file to test
			r, err := conn.Retr(file.Name)
			if err != nil {
				checkResult.Error = "failed to retrieve file " + file.Name
				checkResult.Debug = "creds used were " + username + ":" + password
				response <- checkResult
				return
			}
			defer func() {
				if err := r.Close(); err != nil {
					slog.Error("failed to close ftp reader", "error", err)
				}
			}()
			content, err := evaluateTransfer(r, file.Regex, file.Hash != "")
			if err != nil {
				checkResult.Error = "failed to read ftp file"
				checkResult.Debug = "tried to read " + file.Name
				response <- checkResult
				return
			}
			if file.Regex != "" {
				if content.regexErr != nil {
					checkResult.Error = "error compiling regex to match for ftp file"
					checkResult.Debug = content.regexErr.Error()
					response <- checkResult
					return
				}
				if !content.regexMatched {
					checkResult.Error = "couldn't find regex in file"
					checkResult.Debug = "couldn't find regex \"" + file.Regex + "\" for " + file.Name
					response <- checkResult
					return
				}
			} else if file.Hash != "" && !strings.EqualFold(content.hash, file.Hash) {
				checkResult.Error = "file hash did not match"
				checkResult.Debug = "file hash " + content.hash + " did not match specified hash " + file.Hash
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
