package api

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/dbaseqp/Quotient/engine/db"
	"gorm.io/gorm"
)

const (
	maxInjectBundleSize    = 100 << 20
	maxInjectExpandedSize  = 250 << 20
	maxInjectArchiveFiles  = 500
	injectManifestFileName = "injects.toml"
)

type injectImportDefinition struct {
	Title       string
	Description string
	OpenAfter   string
	DueAfter    string
	CloseAfter  string
	Files       []string
}

type injectImportManifest struct {
	Inject []injectImportDefinition
}

type preparedInjectImport struct {
	schemas []db.InjectSchema
	files   map[string]*zip.File
}

type injectImportPreview struct {
	Title     string    `json:"title"`
	OpenTime  time.Time `json:"open_time"`
	DueTime   time.Time `json:"due_time"`
	CloseTime time.Time `json:"close_time"`
	Files     []string  `json:"files"`
}

func (a *API) ImportInjects(w http.ResponseWriter, r *http.Request) {
	defer removeUploadTemps(r)
	r.Body = http.MaxBytesReader(w, r.Body, maxInjectBundleSize)
	if err := r.ParseMultipartForm(multipartFileMemory); err != nil {
		WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "The import bundle is invalid or exceeds 100 MB"})
		return
	}

	bundleHeaders := r.MultipartForm.File["bundle"]
	if len(bundleHeaders) != 1 {
		WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "An import ZIP bundle is required"})
		return
	}

	fileHeader := bundleHeaders[0]
	bundle, err := fileHeader.Open()
	if err != nil {
		WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "Failed to open import bundle"})
		return
	}
	// nolint:errcheck
	defer bundle.Close()

	archive, err := zip.NewReader(bundle, fileHeader.Size)
	if err != nil {
		WriteJSON(w, http.StatusBadRequest, map[string]any{"error": "Import bundle must be a valid ZIP file"})
		return
	}

	anchor, anchorSource, err := a.injectScheduleAnchor()
	if err != nil {
		WriteJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	existing, err := a.eng.DB.GetInjects()
	if err != nil {
		WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to check existing injects"})
		return
	}
	prepared, err := prepareInjectImport(archive, anchor, existing)
	if err != nil {
		WriteJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}

	preview := make([]injectImportPreview, len(prepared.schemas))
	for i, schema := range prepared.schemas {
		preview[i] = injectImportPreview{
			Title:     schema.Title,
			OpenTime:  schema.OpenTime,
			DueTime:   schema.DueTime,
			CloseTime: schema.CloseTime,
			Files:     schema.InjectFileNames,
		}
	}

	if r.URL.Query().Get("preview") == "1" {
		WriteJSON(w, http.StatusOK, map[string]any{
			"anchor":        anchor,
			"anchor_source": anchorSource,
			"injects":       preview,
		})
		return
	}

	if err := a.createImportedInjects(prepared); err != nil {
		if errors.Is(err, gorm.ErrDuplicatedKey) {
			WriteJSON(w, http.StatusConflict, map[string]any{"error": "An inject title already exists"})
			return
		}
		WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to import injects"})
		return
	}

	// If the first competition start raced with this import, ensure the newly
	// created rows use the persisted actual start rather than the planned one.
	latestStart, err := a.eng.DB.GetCompetitionStart()
	if err != nil {
		WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": "Injects were imported, but the competition start could not be verified"})
		return
	}
	if latestStart != nil && !latestStart.Equal(anchor) {
		if err := a.eng.DB.RecalculateImportedInjectTimes(*latestStart); err != nil {
			WriteJSON(w, http.StatusInternalServerError, map[string]any{"error": "Injects were imported, but their schedule could not be updated to the actual start"})
			return
		}
		anchor = *latestStart
		anchorSource = "actual"
		for i, schema := range prepared.schemas {
			preview[i].OpenTime = anchor.Add(time.Duration(*schema.OpenOffset) * time.Second)
			preview[i].DueTime = anchor.Add(time.Duration(*schema.DueOffset) * time.Second)
			preview[i].CloseTime = anchor.Add(time.Duration(*schema.CloseOffset) * time.Second)
		}
	}

	WriteJSON(w, http.StatusCreated, map[string]any{
		"message":       fmt.Sprintf("Imported %d injects", len(prepared.schemas)),
		"anchor":        anchor,
		"anchor_source": anchorSource,
		"injects":       preview,
	})
}

func (a *API) injectScheduleAnchor() (time.Time, string, error) {
	schedule, err := a.eng.CompetitionSchedule()
	if err != nil {
		return time.Time{}, "", fmt.Errorf("failed to read competition schedule: %w", err)
	}
	if schedule.StartedAt != nil {
		return *schedule.StartedAt, "actual", nil
	}
	if schedule.Start != nil {
		return *schedule.Start, "planned", nil
	}
	return time.Time{}, "", errors.New("a competition start is required for inject imports: set one on /admin/engine or with InjectSettings.CompetitionStartTime and CompetitionTimezone in event.conf")
}

func prepareInjectImport(archive *zip.Reader, anchor time.Time, existing []db.InjectSchema) (*preparedInjectImport, error) {
	if len(archive.File) > maxInjectArchiveFiles {
		return nil, fmt.Errorf("import bundle contains more than %d files", maxInjectArchiveFiles)
	}

	archiveFiles := make(map[string]*zip.File, len(archive.File))
	remaining := uint64(maxInjectExpandedSize)
	for _, archivedFile := range archive.File {
		if archivedFile.FileInfo().IsDir() || strings.HasPrefix(archivedFile.Name, "__MACOSX/") {
			continue
		}
		cleanName := path.Clean(archivedFile.Name)
		if cleanName != archivedFile.Name || path.IsAbs(cleanName) || strings.Contains(cleanName, "/") || cleanName == "." {
			return nil, fmt.Errorf("archive files must be in the ZIP root: %q", archivedFile.Name)
		}
		if archivedFile.UncompressedSize64 > remaining {
			return nil, errors.New("expanded import bundle exceeds 250 MB")
		}
		remaining -= archivedFile.UncompressedSize64
		if _, exists := archiveFiles[cleanName]; exists {
			return nil, fmt.Errorf("duplicate archive file %q", cleanName)
		}
		if cleanName != injectManifestFileName {
			// Read through EOF so archive/zip can validate unlisted files too.
			if err := copyInjectArchiveFile(io.Discard, archivedFile); err != nil {
				return nil, fmt.Errorf("failed to read %q: %w", cleanName, err)
			}
		}
		archiveFiles[cleanName] = archivedFile
	}

	manifestFile, ok := archiveFiles[injectManifestFileName]
	if !ok {
		return nil, fmt.Errorf("%s is required in the ZIP root", injectManifestFileName)
	}
	definitions, err := readInjectManifest(manifestFile)
	if err != nil {
		return nil, err
	}

	titles := make(map[string]struct{}, len(existing)+len(definitions))
	for _, inject := range existing {
		titles[inject.Title] = struct{}{}
	}

	prepared := &preparedInjectImport{
		schemas: make([]db.InjectSchema, 0, len(definitions)),
		files:   archiveFiles,
	}
	for i, definition := range definitions {
		entry, err := prepareInjectDefinition(definition, anchor, archiveFiles, titles)
		if err != nil {
			return nil, fmt.Errorf("inject %d: %w", i+1, err)
		}
		titles[entry.Title] = struct{}{}
		prepared.schemas = append(prepared.schemas, entry)
	}
	return prepared, nil
}

func readInjectManifest(file *zip.File) ([]injectImportDefinition, error) {
	reader, err := file.Open()
	if err != nil {
		return nil, fmt.Errorf("failed to read %q: %w", file.Name, err)
	}
	// nolint:errcheck
	defer reader.Close()
	var manifest injectImportManifest
	metadata, err := toml.NewDecoder(reader).Decode(&manifest)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", injectManifestFileName, err)
	}
	if undecoded := metadata.Undecoded(); len(undecoded) > 0 {
		return nil, fmt.Errorf("unknown field in %s: %s", injectManifestFileName, undecoded[0].String())
	}
	if len(manifest.Inject) == 0 {
		return nil, errors.New("injects.toml must contain at least one [[Inject]] entry")
	}
	return manifest.Inject, nil
}

func prepareInjectDefinition(definition injectImportDefinition, anchor time.Time, archiveFiles map[string]*zip.File, titles map[string]struct{}) (db.InjectSchema, error) {
	definition.Title = strings.TrimSpace(definition.Title)
	if definition.Title == "" {
		return db.InjectSchema{}, errors.New("title is required")
	}
	if _, exists := titles[definition.Title]; exists {
		return db.InjectSchema{}, fmt.Errorf("inject title %q already exists or is duplicated", definition.Title)
	}
	if definition.Description == "" {
		definition.Description = "See attached files."
	}

	openAfter, err := parseInjectOffset("OpenAfter", definition.OpenAfter, true)
	if err != nil {
		return db.InjectSchema{}, err
	}
	dueAfter, err := parseInjectOffset("DueAfter", definition.DueAfter, true)
	if err != nil {
		return db.InjectSchema{}, err
	}
	closeValue := definition.CloseAfter
	if closeValue == "" {
		closeValue = definition.DueAfter
	}
	closeAfter, err := parseInjectOffset("CloseAfter", closeValue, true)
	if err != nil {
		return db.InjectSchema{}, err
	}
	if openAfter > dueAfter {
		return db.InjectSchema{}, errors.New("OpenAfter must be before or equal to DueAfter")
	}
	if dueAfter > closeAfter {
		return db.InjectSchema{}, errors.New("DueAfter must be before or equal to CloseAfter")
	}

	seenFiles := make(map[string]struct{}, min(len(definition.Files), len(archiveFiles)))
	for _, fileName := range definition.Files {
		if fileName == "" || filepath.Base(fileName) != fileName || strings.Contains(fileName, "\\") || fileName == injectManifestFileName {
			return db.InjectSchema{}, fmt.Errorf("invalid attachment name %q", fileName)
		}
		if _, exists := seenFiles[fileName]; exists {
			return db.InjectSchema{}, fmt.Errorf("attachment %q is listed more than once", fileName)
		}
		if _, exists := archiveFiles[fileName]; !exists {
			return db.InjectSchema{}, fmt.Errorf("attachment %q is missing from the ZIP", fileName)
		}
		seenFiles[fileName] = struct{}{}
	}

	openSeconds := int64(openAfter / time.Second)
	dueSeconds := int64(dueAfter / time.Second)
	closeSeconds := int64(closeAfter / time.Second)
	return db.InjectSchema{
		Title:           definition.Title,
		Description:     definition.Description,
		OpenTime:        anchor.Add(openAfter),
		DueTime:         anchor.Add(dueAfter),
		CloseTime:       anchor.Add(closeAfter),
		InjectFileNames: definition.Files,
		OpenOffset:      &openSeconds,
		DueOffset:       &dueSeconds,
		CloseOffset:     &closeSeconds,
	}, nil
}

func parseInjectOffset(field, value string, required bool) (time.Duration, error) {
	if value == "" {
		if required {
			return 0, fmt.Errorf("%s is required", field)
		}
		return 0, nil
	}
	duration, err := time.ParseDuration(value)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration such as 30m or 2h15m", field)
	}
	if duration < 0 || duration%time.Second != 0 {
		return 0, fmt.Errorf("%s must be a non-negative whole-second duration", field)
	}
	return duration, nil
}

func copyInjectArchiveFile(destination io.Writer, file *zip.File) error {
	reader, err := file.Open()
	if err != nil {
		return err
	}
	// nolint:errcheck
	defer reader.Close()
	_, err = io.Copy(destination, reader)
	return err
}

func (a *API) createImportedInjects(prepared *preparedInjectImport) error {
	created, err := a.eng.DB.CreateInjectBatch(prepared.schemas)
	if err != nil {
		return err
	}

	createdDirs := make([]string, 0, len(created))
	cleanup := func() {
		for _, dir := range createdDirs {
			_ = os.RemoveAll(dir)
		}
		createdIDs := make([]uint, len(created))
		for i, inject := range created {
			createdIDs[i] = inject.ID
		}
		_ = a.eng.DB.DeleteInjectBatch(createdIDs)
	}

	for _, inject := range created {
		subDir := filepath.Join("injects", fmt.Sprintf("%d", inject.ID))
		if err := SafeMkdirAll("config", subDir, 0750); err != nil {
			cleanup()
			return err
		}
		uploadDir := filepath.Join("config", subDir)
		createdDirs = append(createdDirs, uploadDir)
		for _, fileName := range inject.InjectFileNames {
			destination, err := SafeCreate(uploadDir, fileName)
			if err != nil {
				cleanup()
				return err
			}
			copyErr := copyInjectArchiveFile(destination, prepared.files[fileName])
			closeErr := destination.Close()
			if copyErr != nil || closeErr != nil {
				cleanup()
				return errors.Join(copyErr, closeErr)
			}
		}
	}
	return nil
}
