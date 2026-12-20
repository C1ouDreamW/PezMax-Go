package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"
)

const rootUsage = `pezmax — PezMax 资料检索与复习目录工作区

用法:
  pezmax auth login [--base-url URL] [--username NAME]
  pezmax auth status
  pezmax auth logout
  pezmax search [关键词...] [--subject 科目] [--school 学校]
                [--year-from 2020] [--year-to 2025] [--type 1]
                [--page 1] [--limit 20]
  pezmax show <file-123>
  pezmax download <file-123> --out <目录> [--force]
  pezmax workspace init <目录>
  pezmax workspace inventory <目录> [--limit 100]
  pezmax version

检索与查看是公开只读接口，不需要登录；下载使用 PezMax 登录会话并记录下载。
登录请由用户在终端完成，不要把密码或令牌发到对话里。
所有数据命令输出 JSON，成功时 ok=true，失败时 stderr 为
{"ok":false,"error":{"code":"...","message":"..."}}。

环境变量:
  PEZMAX_BASE_URL  PezMax 服务地址（例如 http://127.0.0.1:9033）
  PEZMAX_TOKEN     可选，平台登录令牌（不要写进命令参数或对话）
  PEZMAX_CONFIG    可选，登录配置文件路径
`

const searchUsage = `用法: pezmax search [关键词...] [选项]
  --subject 科目   --school 学校   --type 1..7 或 期末/期中/补考/资料/其他学校/神秘文件/电子书
  --year-from 2020 --year-to 2025 --page 1 --limit 20（1..50）
至少提供关键词、科目、学校、年份或类型之一。页码从 1 开始；hasMore 表示还有下一页。
`

const downloadUsage = `用法: pezmax download <file-123> --out <目录> [--force]
--out 是目录；文件保存为 file-<resourceId>-<安全标题>.<扩展名>。
目标文件相同时保留原文件；不同内容时默认拒绝覆盖（需要 --force）。
下载会以登录用户身份记录一次平台下载。缺少登录时先由用户运行 pezmax auth login。
`

func addCommonFlags(fs *flag.FlagSet, g *globalOptions) {
	fs.StringVar(&g.baseURL, "base-url", g.baseURL, "PezMax 服务地址，覆盖 PEZMAX_BASE_URL 和配置")
	fs.StringVar(&g.config, "config", g.config, "登录配置文件路径，覆盖 PEZMAX_CONFIG")
	fs.Bool("json", false, "兼容参数；输出始终为 JSON")
}

func usageError(err error) error {
	return errf("INVALID_ARGUMENT", "参数无效："+err.Error()+"（使用 --help 查看用法）")
}

// parseInterspersed accepts flags on either side of a positional argument, as
// people and agents naturally write `search "高数" --school 示例大学`. The
// standard flag package stops at the first positional, so split the tokens
// first and let the standard parser keep doing schema/help handling.
func parseInterspersed(fs *flag.FlagSet, args []string) error {
	flagArgs := make([]string, 0, len(args))
	positionals := make([]string, 0)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positionals = append(positionals, args[i+1:]...)
			break
		}
		if len(arg) < 2 || arg[0] != '-' {
			positionals = append(positionals, arg)
			continue
		}
		flagArgs = append(flagArgs, arg)
		if strings.Contains(arg, "=") {
			continue
		}
		name := strings.TrimLeft(arg, "-")
		defined := fs.Lookup(name)
		if defined == nil || flagIsBool(defined) {
			continue
		}
		if i+1 < len(args) {
			i++
			flagArgs = append(flagArgs, args[i])
		}
	}
	return fs.Parse(append(flagArgs, positionals...))
}

func flagIsBool(f *flag.Flag) bool {
	type boolFlag interface{ IsBoolFlag() bool }
	if b, ok := f.Value.(boolFlag); ok {
		return b.IsBoolFlag()
	}
	return false
}

type cliRunner struct {
	stdin  io.Reader
	stdout io.Writer
	stderr io.Writer
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	a := &cliRunner{stdin: stdin, stdout: stdout, stderr: stderr}
	g := globalOptions{}
	fs := flag.NewFlagSet("pezmax", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addCommonFlags(fs, &g)
	versionFlag := fs.Bool("version", false, "显示版本")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, rootUsage)
			return 0
		}
		return a.fail(usageError(err))
	}
	if *versionFlag {
		fmt.Fprintln(stdout, Version)
		return 0
	}
	rest := fs.Args()
	if len(rest) == 0 {
		fmt.Fprint(stderr, rootUsage)
		return 2
	}
	command := rest[0]
	rest = rest[1:]
	var err error
	switch command {
	case "help":
		fmt.Fprint(stdout, rootUsage)
		return 0
	case "version":
		fmt.Fprintln(stdout, Version)
		return 0
	case "search":
		err = a.cmdSearch(g, rest)
	case "show":
		err = a.cmdShow(g, rest)
	case "download":
		err = a.cmdDownload(g, rest)
	case "auth":
		err = a.cmdAuth(g, rest)
	case "workspace":
		err = a.cmdWorkspace(g, rest)
	default:
		err = errf("INVALID_ARGUMENT", "未知命令。使用 `pezmax --help` 查看可用命令。")
	}
	if err != nil {
		return a.fail(err)
	}
	return 0
}

func (a *cliRunner) fail(err error) int {
	var cliErr *cliError
	if !errors.As(err, &cliErr) {
		cliErr = errf("INTERNAL_ERROR", "命令执行失败。")
	}
	writeError(a.stderr, cliErr)
	if cliErr.Exit != 0 {
		return cliErr.Exit
	}
	if cliErr.Code == "OUTPUT_ERROR" {
		return 1
	}
	return errorExit(cliErr.Code)
}

func commandContext(timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), timeout)
}

func (a *cliRunner) cmdSearch(g globalOptions, args []string) error {
	fs := flag.NewFlagSet("search", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addCommonFlags(fs, &g)
	var subject, school, typeValue string
	var yearFrom, yearTo, page, limit int
	fs.StringVar(&subject, "subject", "", "科目")
	fs.StringVar(&school, "school", "", "学校")
	fs.StringVar(&typeValue, "type", "", "资料类型数字或名称")
	fs.IntVar(&yearFrom, "year-from", 0, "起始年份")
	fs.IntVar(&yearTo, "year-to", 0, "结束年份")
	fs.IntVar(&page, "page", 1, "页码")
	fs.IntVar(&limit, "limit", 20, "每页数量")
	if err := parseInterspersed(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(a.stdout, searchUsage)
			return nil
		}
		return usageError(err)
	}
	fileType, err := resolveFileType(typeValue)
	if err != nil {
		return err
	}
	q := searchQuery{
		Keyword:  strings.Join(fs.Args(), " "),
		Subject:  subject,
		School:   school,
		YearFrom: yearFrom,
		YearTo:   yearTo,
		FileType: fileType,
		Page:     page,
		Limit:    limit,
	}
	if err := validateSearchQuery(&q); err != nil {
		return err
	}
	s, err := loadSettings(g)
	if err != nil {
		return err
	}
	if s.BaseURL == "" {
		return errf("CONFIG_ERROR", "尚未配置 PezMax 服务地址。请运行 `pezmax auth login --base-url <地址>`，或设置 PEZMAX_BASE_URL。")
	}
	client, err := newAPIClient(s.BaseURL, "")
	if err != nil {
		return err
	}
	ctx, cancel := commandContext(30 * time.Second)
	defer cancel()
	result, err := client.search(ctx, q)
	if err != nil {
		return err
	}
	return writeJSON(a.stdout, result)
}

type showResult struct {
	OK       bool     `json:"ok"`
	Resource Resource `json:"resource"`
}

func (a *cliRunner) cmdShow(g globalOptions, args []string) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	addCommonFlags(fs, &g)
	if err := parseInterspersed(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(a.stdout, "用法: pezmax show <file-123>")
			return nil
		}
		return usageError(err)
	}
	if fs.NArg() != 1 {
		return errf("INVALID_ARGUMENT", "用法: pezmax show <file-123>")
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
	client, err := newAPIClient(s.BaseURL, "")
	if err != nil {
		return err
	}
	ctx, cancel := commandContext(20 * time.Second)
	defer cancel()
	resource, err := client.show(ctx, id, resourceID)
	if err != nil {
		return err
	}
	return writeJSON(a.stdout, showResult{OK: true, Resource: resource})
}
