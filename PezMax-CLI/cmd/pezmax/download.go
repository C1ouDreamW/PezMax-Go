package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const maxDownloadBytes int64 = 2 << 30 // 2 GiB; guards an accidentally endless stream.

type downloadResult struct {
	OK             bool     `json:"ok"`
	Resource       Resource `json:"resource"`
	Path           string   `json:"path"`
	Bytes          int64    `json:"bytes"`
	SHA256         string   `json:"sha256"`
	AlreadyPresent bool     `json:"alreadyPresent"`
}

func (a *cliRunner) cmdDownload(g globalOptions, args []string) error {
	fs := flag.NewFlagSet("download", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addCommonFlags(fs, &g)
	var outDir string
	var force bool
	fs.StringVar(&outDir, "out", "", "输出目录")
	fs.BoolVar(&force, "force", false, "目标同名但内容不同时覆盖")
	if err := parseInterspersed(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(a.stdout, downloadUsage)
			return nil
		}
		return usageError(err)
	}
	if fs.NArg() != 1 {
		return errf("INVALID_ARGUMENT", "用法: pezmax download <file-123> --out <目录> [--force]")
	}
	if strings.TrimSpace(outDir) == "" {
		return errf("INVALID_ARGUMENT", "必须用 --out 指定一个输出目录。")
	}
	id, resourceID, err := parseResourceID(fs.Arg(0))
	if err != nil {
		return err
	}
	s, err := loadSettings(g)
	if err != nil {
		return err
	}
	if s.BaseURL == "" {
		return errf("CONFIG_ERROR", "尚未配置 PezMax 服务地址。请运行 `pezmax auth login --base-url <地址>`，或设置 PEZMAX_BASE_URL。")
	}
	if s.Token == "" {
		return errf("AUTH_REQUIRED", "尚未登录 PezMax。请由用户在终端运行 `pezmax auth login` 完成登录，再重试下载。")
	}
	client, err := newAPIClient(s.BaseURL, s.Token)
	if err != nil {
		return err
	}
	metaCtx, metaCancel := commandContext(25 * time.Second)
	resource, err := client.show(metaCtx, id, resourceID)
	metaCancel()
	if err != nil {
		return err
	}
	out, err := filepath.Abs(strings.TrimSpace(outDir))
	if err != nil {
		return errf("INVALID_ARGUMENT", "输出目录无效。")
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return errf("IO_ERROR", "无法创建输出目录。")
	}
	info, err := os.Stat(out)
	if err != nil || !info.IsDir() {
		return errf("INVALID_ARGUMENT", "输出路径必须是一个目录。")
	}
	ctx, cancel := commandContext(15 * time.Minute)
	defer cancel()
	result, err := downloadResource(ctx, client, resource, id, out, force)
	if err != nil {
		return err
	}
	return writeJSON(a.stdout, result)
}

func sanitizeFileTitle(title string) string {
	// Keep the resource id as the stable prefix. This function only has to make
	// the descriptive suffix a single safe component on Windows, macOS, Linux.
	var b strings.Builder
	lastSpace := false
	for _, r := range title {
		if unicode.IsControl(r) || r == '<' || r == '>' || r == ':' || r == '"' || r == '/' || r == '\\' || r == '|' || r == '?' || r == '*' {
			r = ' '
		}
		if unicode.IsSpace(r) {
			if lastSpace {
				continue
			}
			lastSpace = true
			b.WriteByte(' ')
			continue
		}
		lastSpace = false
		b.WriteRune(r)
	}
	value := strings.TrimSpace(b.String())
	value = strings.TrimRight(value, " .")
	runes := []rune(value)
	if len(runes) > 60 {
		value = string(runes[:60])
	}
	value = strings.TrimRight(value, " .")
	if value == "" {
		value = "resource"
	}
	return value
}

func downloadFileName(resource Resource) (string, error) {
	id, _, err := parseResourceID(resource.ResourceID)
	if err != nil {
		return "", errf("UPSTREAM_INVALID", "资源 ID 无效，无法确定下载文件名。")
	}
	format := strings.ToLower(strings.TrimSpace(resource.Format))
	format = strings.TrimLeft(format, ".")
	if format != "" {
		var safe strings.Builder
		for _, r := range format {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
				safe.WriteRune(r)
			}
		}
		format = safe.String()
		if len(format) > 10 {
			format = format[:10]
		}
	}
	base := fmt.Sprintf("file-%d-%s", id, sanitizeFileTitle(resource.Title))
	if format != "" && !strings.EqualFold(filepath.Ext(base), "."+format) {
		base += "." + format
	}
	return base, nil
}

func authErrorFromResponse(resp *http.Response) *cliError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorResponseBody))
	message := boundedMessage(raw)
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		if message == "" {
			message = "PeZmax 登录已失效，请重新运行 `pezmax auth login`。"
		}
		return errf("AUTH_EXPIRED", message)
	case http.StatusNotFound:
		if message == "" {
			message = "未找到该资源或文件内容不可用。"
		}
		return errf("NOT_FOUND", message)
	default:
		if message == "" {
			message = fmt.Sprintf("PezMax 下载服务返回了 HTTP %d。", resp.StatusCode)
		}
		return errf("UPSTREAM_ERROR", message)
	}
}

func downloadResource(ctx context.Context, client *apiClient, resource Resource, id int64, outDir string, force bool) (downloadResult, error) {
	name, err := downloadFileName(resource)
	if err != nil {
		return downloadResult{}, err
	}
	dest := filepath.Join(outDir, name)
	if info, err := os.Lstat(dest); err == nil {
		if !info.Mode().IsRegular() {
			return downloadResult{}, errf("DEST_NOT_REGULAR", "目标路径已存在但不是普通文件，已拒绝覆盖。")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return downloadResult{}, errf("IO_ERROR", "无法检查目标文件。")
	}

	values := url.Values{}
	values.Set("fileId", strconv.FormatInt(id, 10))
	req, err := http.NewRequestWithContext(ctx, "GET", client.endpoint("datum/download/file", values), nil)
	if err != nil {
		return downloadResult{}, errf("INVALID_ARGUMENT", "无法创建下载请求。")
	}
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", "pezmax/"+Version)
	if client.token != "" {
		req.Header.Set("Authorization", "Bearer "+client.token)
	}
	resp, err := client.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return downloadResult{}, errf("NETWORK_ERROR", "下载超时或已取消，请稍后重试。")
		}
		return downloadResult{}, errf("NETWORK_ERROR", "无法连接 PezMax 下载服务，请检查服务地址与网络后重试。")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return downloadResult{}, authErrorFromResponse(resp)
	}
	if resp.ContentLength > maxDownloadBytes {
		return downloadResult{}, errf("UPSTREAM_ERROR", "文件超过 2 GiB 的下载上限。")
	}

	tmp, err := os.CreateTemp(outDir, ".pezmax-*.part")
	if err != nil {
		return downloadResult{}, errf("IO_ERROR", "无法在输出目录写入临时文件。")
	}
	tmpPath := tmp.Name()
	removeTemp := true
	defer func() {
		if removeTemp {
			_ = os.Remove(tmpPath)
		}
	}()
	hash := sha256.New()
	written, copyErr := io.Copy(io.MultiWriter(tmp, hash), io.LimitReader(resp.Body, maxDownloadBytes+1))
	if copyErr != nil {
		_ = tmp.Close()
		return downloadResult{}, errf("NETWORK_ERROR", "下载中断，临时文件已丢弃，请重试。")
	}
	if written > maxDownloadBytes {
		_ = tmp.Close()
		return downloadResult{}, errf("UPSTREAM_ERROR", "文件超过 2 GiB 的下载上限。")
	}
	if resp.ContentLength >= 0 && written != resp.ContentLength {
		_ = tmp.Close()
		return downloadResult{}, errf("UPSTREAM_INVALID", "下载字节数与响应不一致，临时文件已丢弃。")
	}
	if err := tmp.Close(); err != nil {
		return downloadResult{}, errf("IO_ERROR", "无法完成临时文件写入。")
	}
	digest := hex.EncodeToString(hash.Sum(nil))

	result := downloadResult{
		OK:       true,
		Resource: resource,
		Path:     dest,
		Bytes:    written,
		SHA256:   digest,
	}
	existing, statErr := os.Lstat(dest)
	if statErr == nil {
		if !existing.Mode().IsRegular() {
			return downloadResult{}, errf("DEST_NOT_REGULAR", "目标路径已存在但不是普通文件，已拒绝覆盖。")
		}
		existingHash, existingBytes, hashErr := hashFile(dest)
		if hashErr != nil {
			return downloadResult{}, errf("IO_ERROR", "无法读取已存在的目标文件。")
		}
		if existingBytes == written && existingHash == digest {
			result.AlreadyPresent = true
			return result, nil
		}
		if !force {
			return downloadResult{}, errf("DEST_EXISTS", "目标文件已存在且内容不同；确认后用 --force 覆盖，或换一个 --out 目录。")
		}
		if err := os.Remove(dest); err != nil {
			return downloadResult{}, errf("IO_ERROR", "无法替换已有目标文件。")
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return downloadResult{}, errf("IO_ERROR", "无法检查目标文件。")
	}
	if err := os.Rename(tmpPath, dest); err != nil {
		return downloadResult{}, errf("IO_ERROR", "无法将下载文件保存到目标位置。")
	}
	removeTemp = false
	_ = os.Chmod(dest, 0o600)
	return result, nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
