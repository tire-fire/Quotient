package checks

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"regexp"
)

type transferContent struct {
	regexMatched bool
	regexErr     error
	hash         string
}

func evaluateTransfer(r io.Reader, pattern string, computeHash bool) (transferContent, error) {
	var content transferContent
	if pattern != "" {
		re, err := regexp.Compile(pattern)
		if err == nil {
			content.regexMatched, err = matchTransfer(r, re)
			return content, err
		}
		// Transfer read errors take precedence over invalid patterns.
		content.regexErr = err
	} else if computeHash {
		h := sha256.New()
		if _, err := io.Copy(h, r); err != nil {
			return content, err
		}
		var digest [sha256.Size]byte
		content.hash = hex.EncodeToString(h.Sum(digest[:0]))
		return content, nil
	}

	_, err := io.Copy(io.Discard, r)
	return content, err
}

func matchTransfer(r io.Reader, re *regexp.Regexp) (bool, error) {
	input := &transferRuneReader{Reader: bufio.NewReaderSize(r, 32*1024)}
	matched := re.MatchReader(input)
	if input.err == io.EOF {
		return matched, nil
	}
	if input.err != nil {
		return false, input.err
	}

	// Drain through Read: bufio.Reader.WriteTo can bypass an error buffered with data.
	if _, err := io.Copy(io.Discard, struct{ io.Reader }{input.Reader}); err != nil {
		return false, err
	}
	return matched, nil
}

type transferRuneReader struct {
	*bufio.Reader
	err error
}

func (r *transferRuneReader) ReadRune() (rune, int, error) {
	// MatchReader treats all errors as EOF; retain the first error for the caller.
	if r.err != nil {
		return 0, 0, r.err
	}
	c, size, err := r.Reader.ReadRune()
	r.err = err
	return c, size, err
}
