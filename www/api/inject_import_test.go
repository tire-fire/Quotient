package api

import (
	"archive/zip"
	"bytes"
	"testing"
	"time"

	"github.com/dbaseqp/Quotient/engine/db"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func makeInjectImportArchive(t *testing.T, files map[string]string) *zip.Reader {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, contents := range files {
		file, err := writer.Create(name)
		require.NoError(t, err)
		_, err = file.Write([]byte(contents))
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())
	archive, err := zip.NewReader(bytes.NewReader(buffer.Bytes()), int64(buffer.Len()))
	require.NoError(t, err)
	return archive
}

func TestPrepareInjectImport(t *testing.T) {
	anchor := time.Date(2027, time.March, 19, 15, 0, 0, 0, time.UTC)
	archive := makeInjectImportArchive(t, map[string]string{
		"injects.toml": `
[[Inject]]
Title = "Executive Briefing"
OpenAfter = "30m"
DueAfter = "1h30m"
Files = ["brief.pdf", "empty.txt"]

[[Inject]]
Title = "Follow-up"
Description = "Review the briefing."
OpenAfter = "1h30m"
DueAfter = "2h"
CloseAfter = "2h15m"
Files = ["brief.pdf"]
`,
		"brief.pdf": "%PDF fixture",
		"empty.txt": "",
		"extra.txt": "unlisted but valid",
	})

	prepared, err := prepareInjectImport(archive, anchor, nil)
	require.NoError(t, err)
	require.Len(t, prepared.schemas, 2)
	briefing, followUp := prepared.schemas[0], prepared.schemas[1]
	assert.Equal(t, "See attached files.", briefing.Description)
	assert.Equal(t, anchor.Add(30*time.Minute), briefing.OpenTime)
	assert.Equal(t, anchor.Add(90*time.Minute), briefing.DueTime)
	assert.Equal(t, briefing.DueTime, briefing.CloseTime)
	assert.Equal(t, int64(1800), *briefing.OpenOffset)
	assert.Equal(t, "Review the briefing.", followUp.Description)
	assert.Equal(t, anchor.Add(135*time.Minute), followUp.CloseTime)
	assert.Equal(t, []string{"brief.pdf", "empty.txt"}, []string(briefing.InjectFileNames))
	assert.Equal(t, []string{"brief.pdf"}, []string(followUp.InjectFileNames))

	for _, inject := range prepared.schemas {
		for _, name := range inject.InjectFileNames {
			var destination bytes.Buffer
			require.NoError(t, copyInjectArchiveFile(&destination, prepared.files[name]))
			if name == "brief.pdf" {
				assert.Equal(t, "%PDF fixture", destination.String())
			} else {
				assert.Empty(t, destination.String())
			}
		}
	}
}

func TestPrepareInjectImportRejectsChecksumErrors(t *testing.T) {
	for _, name := range []string{"injects.toml", "brief.pdf", "unlisted.txt"} {
		t.Run(name, func(t *testing.T) {
			archive := makeInjectImportArchive(t, map[string]string{
				"injects.toml": `[[Inject]]
Title = "Briefing"
OpenAfter = "0s"
DueAfter = "1h"
Files = ["brief.pdf"]`,
				"brief.pdf":    "%PDF fixture",
				"unlisted.txt": "unlisted fixture",
			})
			for _, file := range archive.File {
				if file.Name == name {
					file.CRC32 ^= 1
					break
				}
			}
			_, err := prepareInjectImport(archive, time.Now(), nil)
			require.ErrorIs(t, err, zip.ErrChecksum)
			assert.ErrorContains(t, err, name)
		})
	}
}

func TestPrepareInjectImportRejectsInvalidBundle(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		files    map[string]string
		existing []db.InjectSchema
		contains string
	}{
		{
			name: "missing attachment",
			manifest: `[[Inject]]
Title = "Missing"
OpenAfter = "0s"
DueAfter = "1h"
Files = ["missing.pdf"]`,
			contains: "missing from the ZIP",
		},
		{
			name: "invalid ordering",
			manifest: `[[Inject]]
Title = "Ordering"
OpenAfter = "2h"
DueAfter = "1h"`,
			contains: "OpenAfter must be before",
		},
		{
			name: "existing title",
			manifest: `[[Inject]]
Title = "Existing"
OpenAfter = "0s"
DueAfter = "1h"`,
			existing: []db.InjectSchema{{Title: "Existing"}},
			contains: "already exists",
		},
		{
			name: "unknown field",
			manifest: `[[Inject]]
Title = "Unknown"
OpenAfter = "0s"
DueAfter = "1h"
Surprise = true`,
			contains: "unknown field",
		},
		{
			name: "nested archive path",
			manifest: `[[Inject]]
Title = "Nested"
OpenAfter = "0s"
DueAfter = "1h"`,
			files:    map[string]string{"folder/file.pdf": "content"},
			contains: "ZIP root",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			files := map[string]string{"injects.toml": test.manifest}
			for name, contents := range test.files {
				files[name] = contents
			}
			archive := makeInjectImportArchive(t, files)
			_, err := prepareInjectImport(archive, time.Now(), test.existing)
			require.Error(t, err)
			assert.Contains(t, err.Error(), test.contains)
		})
	}
}
