package checks

import (
	"context"
	"io"
	"log/slog"
	"math/rand"
	"regexp"

	"github.com/hirochachacha/go-smb2"
)

type Smb struct {
	Service
	Domain string
	Share  string
	File   []smbFile
}

type smbFile struct {
	Name  string
	Hash  string
	Regex string
}

func (c Smb) Run(ctx context.Context, teamID uint, teamIdentifier string, roundID uint) Result {
	return c.Service.run(ctx, teamID, teamIdentifier, roundID, func(checkResult Result) Result {
		var username, password string
		if len(c.CredLists) == 0 {
			username, password = "guest", ""
		} else {
			var err error
			username, password, err = c.getCreds(teamID)
			if err != nil {
				checkResult.Error = "error getting creds"
				checkResult.Debug = err.Error()
				return checkResult
			}
		}

		conn, err := dialAttempt(ctx, "tcp", checkAddress(c.Target, c.Port))
		if err != nil {
			checkResult.Error = "smb connection failed"
			checkResult.Debug = err.Error()
			return checkResult
		}
		defer func() {
			if err := conn.Close(); err != nil {
				slog.Error("failed to close smb connection", "error", err)
			}
		}()

		d := &smb2.Dialer{
			Initiator: &smb2.NTLMInitiator{
				User:     username,
				Password: password,
			},
		}

		s, err := d.DialContext(ctx, conn)
		if err != nil {
			checkResult.Error = "smb login failed"
			if len(c.CredLists) == 0 {
				checkResult.Debug = err.Error()
			} else {
				checkResult.Debug = "error: " + err.Error() + ", creds " + username + ":" + password
			}
			return checkResult
		}
		s = s.WithContext(ctx)
		// nolint:errcheck
		defer s.Logoff()

		if len(c.File) > 0 {
			fs, err := s.Mount(c.Share)
			if err != nil {
				checkResult.Error = "failed to mount share"
				checkResult.Debug = "share " + c.Share + ", creds " + username + ":" + password
				return checkResult
			}
			fs = fs.WithContext(ctx)
			// nolint:errcheck
			defer fs.Umount()

			file := c.File[rand.Intn(len(c.File))] // #nosec G404 -- non-crypto selection of file to test

			f, err := fs.Open(file.Name)
			if err != nil {
				checkResult.Error = "failed to open file"
				checkResult.Debug = "creds " + username + ":" + password + ", file was " + file.Name + " (" + err.Error() + ")"
				return checkResult
			}
			defer func() {
				if err := f.Close(); err != nil {
					slog.Error("failed to close smb file", "error", err)
				}
			}()

			buf, err := io.ReadAll(f)
			if err != nil {
				checkResult.Error = "failed to read file"
				checkResult.Debug = "creds " + username + ":" + password + ", file was " + file.Name + " (" + err.Error() + ")"
				return checkResult
			}

			if file.Regex != "" {
				re, err := regexp.Compile(file.Regex)
				if err != nil {
					checkResult.Error = "error compiling regex to match for smb file"
					checkResult.Debug = err.Error()
					return checkResult
				}
				reFind := re.Find(buf)
				if reFind == nil {
					checkResult.Error = "couldn't find regex in file"
					checkResult.Debug = "couldn't find regex \"" + file.Regex + "\" for " + file.Name
					return checkResult
				}
				checkResult.Status = true
				checkResult.Debug = "smb file " + file.Name + " matched regex, creds " + username + ":" + password
				return checkResult
			} else if file.Hash != "" {
				fileHash, err := StringHash(string(buf))
				if err != nil {
					checkResult.Error = "error calculating file hash"
					checkResult.Debug = "file " + file.Name + ", " + err.Error()
					return checkResult
				} else if fileHash != file.Hash {
					checkResult.Error = "file hash did not match"
					checkResult.Debug = "file " + file.Name + " hash " + fileHash + " did not match specified hash " + file.Hash
					return checkResult
				}

				checkResult.Status = true
				checkResult.Debug = "smb file " + file.Name + " matched hash file, creds " + username + ":" + password
				return checkResult
			} else {
				checkResult.Status = true
				checkResult.Debug = "smb file " + file.Name + " retrieval successful, creds " + username + ":" + password
				return checkResult
			}
		} else {
			checkResult.Status = true
			checkResult.Debug = "smb login succeeded, creds " + username + ":" + password
			return checkResult
		}
	})
}

func (c *Smb) Verify(box string, ip string, points int, timeout int, slapenalty int, slathreshold int) error {
	if c.ServiceType == "" {
		c.ServiceType = "Smb"
	}
	if err := c.Configure(ip, points, timeout, slapenalty, slathreshold); err != nil {
		return err
	}
	if c.Display == "" {
		c.Display = "smb"
	}
	if c.Name == "" {
		c.Name = box + "-" + c.Display
	}
	if c.Port == 0 {
		c.Port = 445
	}

	return nil
}
