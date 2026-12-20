package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const manifestSchemaVersion = 1

var downloadedNamePattern = regexp.MustCompile(`^file-([1-9][0-9]{0,18})-`)

var rootReservedDirectories = map[string]bool{
	".exam-review": true,
	"derived":      true,
	"output":       true,
}

var alwaysSkippedDirectories = map[string]bool{
	".git":         true,
	".svn":         true,
	".hg":          true,
	"node_modules": true,
	".venv":        true,
	"venv":         true,
	"__pycache__":  true,
}

type manifestSummary struct {
	Files           int            `json:"files"`
	Bytes           int64          `json:"bytes"`
	ByKind          map[string]int `json:"byKind"`
	DuplicateGroups int            `json:"duplicateGroups"`
}

type manifestSource struct {
	Path       string `json:"path"`
	Bytes      int64  `json:"bytes"`
	SHA256     string `json:"sha256"`
	Kind       string `json:"kind"`
	Origin     string `json:"origin,omitempty"`
	ResourceID string `json:"resourceId,omitempty"`
}

type manifestDocument struct {
	SchemaVersion   int              `json:"schemaVersion"`
	GeneratedAt     string           `json:"generatedAt"`
	Summary         manifestSummary  `json:"summary"`
	Sources         []manifestSource `json:"sources"`
	DuplicateGroups [][]string       `json:"duplicateGroups"`
}

type inventoryItem struct {
	Path       string `json:"path"`
	Bytes      int64  `json:"bytes"`
	Kind       string `json:"kind"`
	Origin     string `json:"origin,omitempty"`
	ResourceID string `json:"resourceId,omitempty"`
}

type initResult struct {
	OK        bool     `json:"ok"`
	Workspace string   `json:"workspace"`
	Manifest  string   `json:"manifest"`
	Created   []string `json:"created"`
	Existing  []string `json:"existing"`
}

type inventoryResult struct {
	OK              bool            `json:"ok"`
	Workspace       string          `json:"workspace"`
	Manifest        string          `json:"manifest"`
	Summary         manifestSummary `json:"summary"`
	Files           []inventoryItem `json:"files"`
	Omitted         int             `json:"omitted"`
	DuplicateGroups [][]string      `json:"duplicateGroups"`
}

func (a *cliRunner) cmdWorkspace(g globalOptions, args []string) error {
	if len(args) == 0 {
		return errf("INVALID_ARGUMENT", "用法: pezmax workspace <init|inventory> <目录> [选项]")
	}
	switch args[0] {
	case "init":
		if len(args) != 2 {
			return errf("INVALID_ARGUMENT", "用法: pezmax workspace init <目录>")
		}
		if err := a.workspaceInit(args[1]); err != nil {
			return err
		}
		return nil
	case "inventory":
		return a.workspaceInventory(args[1:])
	case "help", "--help":
		fmt.Fprintln(a.stdout, "用法: pezmax workspace <init|inventory> <目录> [选项]")
		return nil
	default:
		return errf("INVALID_ARGUMENT", "用法: pezmax workspace <init|inventory> <目录> [选项]")
	}
}

func ensureDir(abs, rel string, created, existing *[]string) error {
	path := filepath.Join(abs, filepath.FromSlash(rel))
	info, err := os.Stat(path)
	if err == nil {
		if !info.IsDir() {
			return errf("IO_ERROR", "工作区路径被同名文件占用："+rel)
		}
		*existing = append(*existing, rel)
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return errf("IO_ERROR", "无法检查工作区目录。")
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return errf("IO_ERROR", "无法创建工作区目录。")
	}
	*created = append(*created, rel)
	return nil
}

func emptyManifest() manifestDocument {
	return manifestDocument{
		SchemaVersion:   manifestSchemaVersion,
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
		Summary:         manifestSummary{ByKind: map[string]int{}},
		Sources:         []manifestSource{},
		DuplicateGroups: [][]string{},
	}
}

func writeManifest(path string, manifest manifestDocument) error {
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return errf("OUTPUT_ERROR", "无法编码工作区清单。")
	}
	data = append(data, '\n')
	tmp, err := os.CreateTemp(filepath.Dir(path), ".manifest-*.tmp")
	if err != nil {
		return errf("IO_ERROR", "无法写入工作区清单。")
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return errf("IO_ERROR", "无法写入工作区清单。")
	}
	if err := tmp.Close(); err != nil {
		return errf("IO_ERROR", "无法写入工作区清单。")
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return errf("IO_ERROR", "无法保存工作区清单。")
	}
	return nil
}

func (a *cliRunner) workspaceInit(rootInput string) error {
	abs, err := filepath.Abs(strings.TrimSpace(rootInput))
	if err != nil {
		return errf("INVALID_ARGUMENT", "工作区路径无效。")
	}
	if info, err := os.Stat(abs); err == nil && !info.IsDir() {
		return errf("INVALID_ARGUMENT", "工作区路径必须是目录。")
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return errf("IO_ERROR", "无法创建工作区目录。")
	}
	created := []string{}
	existing := []string{}
	for _, rel := range []string{"materials", "materials/pezmax", "derived", "output", ".exam-review"} {
		if err := ensureDir(abs, rel, &created, &existing); err != nil {
			return err
		}
	}
	manifestPath := filepath.Join(abs, ".exam-review", "manifest.json")
	if _, err := os.Stat(manifestPath); errors.Is(err, os.ErrNotExist) {
		if err := writeManifest(manifestPath, emptyManifest()); err != nil {
			return err
		}
	}
	return writeJSON(a.stdout, initResult{OK: true, Workspace: abs, Manifest: manifestPath, Created: created, Existing: existing})
}

func isSkippedFile(name string) bool {
	return strings.HasPrefix(name, "~$") || name == ".DS_Store" || name == "Thumbs.db" || name == "desktop.ini"
}

func sha256OfFile(path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer file.Close()
	hash := sha256.New()
	written, err := io.Copy(hash, file)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(hash.Sum(nil)), written, nil
}

func scanWorkspace(root string) (manifestDocument, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return manifestDocument{}, errf("INVALID_ARGUMENT", "工作区路径无效。")
	}
	if info, err := os.Stat(abs); err != nil || !info.IsDir() {
		return manifestDocument{}, errf("INVALID_ARGUMENT", "工作区目录不存在。请先运行 pezmax workspace init <目录>。")
	}
	if info, err := os.Stat(filepath.Join(abs, ".exam-review")); err != nil || !info.IsDir() {
		return manifestDocument{}, errf("CONFIG_ERROR", "该目录还不是复习工作区。请先运行 pezmax workspace init <目录>。")
	}
	sources := make([]manifestSource, 0)
	byHash := map[string][]string{}
	var totalBytes int64
	byKind := map[string]int{}
	err = filepath.WalkDir(abs, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return errf("IO_ERROR", "无法遍历工作区目录。")
		}
		if path == abs {
			return nil
		}
		rel, err := filepath.Rel(abs, path)
		if err != nil {
			return errf("IO_ERROR", "无法计算工作区相对路径。")
		}
		relSlash := filepath.ToSlash(rel)
		name := entry.Name()
		if entry.IsDir() {
			top := strings.SplitN(relSlash, "/", 2)[0]
			if rootReservedDirectories[top] || alwaysSkippedDirectories[name] {
				return filepath.SkipDir
			}
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		if isSkippedFile(name) {
			return nil
		}
		hash, size, err := sha256OfFile(path)
		if err != nil {
			return errf("IO_ERROR", "无法读取工作区文件："+relSlash)
		}
		kind := strings.TrimPrefix(strings.ToLower(filepath.Ext(name)), ".")
		if kind == "" {
			kind = "other"
		}
		source := manifestSource{Path: relSlash, Bytes: size, SHA256: hash, Kind: kind}
		if match := downloadedNamePattern.FindStringSubmatch(name); match != nil {
			source.Origin = "pezmax"
			source.ResourceID = "file-" + match[1]
		}
		sources = append(sources, source)
		byHash[hash] = append(byHash[hash], relSlash)
		totalBytes += size
		byKind[kind]++
		return nil
	})
	if err != nil {
		return manifestDocument{}, err
	}
	sort.Slice(sources, func(i, j int) bool { return sources[i].Path < sources[j].Path })
	duplicates := make([][]string, 0)
	for _, paths := range byHash {
		if len(paths) > 1 {
			sort.Strings(paths)
			duplicates = append(duplicates, paths)
		}
	}
	sort.Slice(duplicates, func(i, j int) bool { return duplicates[i][0] < duplicates[j][0] })
	manifest := manifestDocument{
		SchemaVersion: manifestSchemaVersion,
		GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
		Summary: manifestSummary{
			Files:           len(sources),
			Bytes:           totalBytes,
			ByKind:          byKind,
			DuplicateGroups: len(duplicates),
		},
		Sources:         sources,
		DuplicateGroups: duplicates,
	}
	return manifest, nil
}

func (a *cliRunner) workspaceInventory(args []string) error {
	// workspace inventory accepts only its root positional argument and --limit;
	// common settings are accepted so global flags remain harmless in scripts.
	fs := flag.NewFlagSet("workspace inventory", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var g globalOptions
	addCommonFlags(fs, &g)
	limit := fs.Int("limit", 100, "最多打印多少条文件（0 只显示摘要）")
	if err := parseInterspersed(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(a.stdout, "用法: pezmax workspace inventory <目录> [--limit 100]")
			return nil
		}
		return usageError(err)
	}
	if fs.NArg() != 1 {
		return errf("INVALID_ARGUMENT", "用法: pezmax workspace inventory <目录> [--limit 100]")
	}
	if *limit < 0 || *limit > 500 {
		return errf("INVALID_ARGUMENT", "--limit 必须在 0–500 之间。")
	}
	abs, err := filepath.Abs(strings.TrimSpace(fs.Arg(0)))
	if err != nil {
		return errf("INVALID_ARGUMENT", "工作区路径无效。")
	}
	manifest, err := scanWorkspace(abs)
	if err != nil {
		return err
	}
	manifestPath := filepath.Join(abs, ".exam-review", "manifest.json")
	if err := writeManifest(manifestPath, manifest); err != nil {
		return err
	}
	shown := manifest.Sources
	if len(shown) > *limit {
		shown = shown[:*limit]
	}
	files := make([]inventoryItem, 0, len(shown))
	for _, source := range shown {
		files = append(files, inventoryItem{
			Path: source.Path, Bytes: source.Bytes, Kind: source.Kind,
			Origin: source.Origin, ResourceID: source.ResourceID,
		})
	}
	result := inventoryResult{
		OK:              true,
		Workspace:       abs,
		Manifest:        manifestPath,
		Summary:         manifest.Summary,
		Files:           files,
		Omitted:         len(manifest.Sources) - len(files),
		DuplicateGroups: manifest.DuplicateGroups,
	}
	return writeJSON(a.stdout, result)
}
