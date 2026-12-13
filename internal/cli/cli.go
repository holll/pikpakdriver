package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"github.com/holll/pikpakdriver/pkg/pikpak"
	"github.com/spf13/cobra"
)

var version = "dev"

type obj = map[string]any
type app struct {
	file, profile          string
	json, started, noRetry bool
	client                 *pikpak.Client
	input                  *bufio.Reader
	stdout, stderr         io.Writer
	partial                any
}

var errUsage = errors.New("参数错误")

func usage(msg string) error { return fmt.Errorf("%w: %s", errUsage, msg) }
func (a *app) success(data any, format string, args ...any) error {
	if a.json {
		return json.NewEncoder(a.stdout).Encode(obj{"success": true, "data": data, "code": 0})
	}
	_, err := fmt.Fprintf(a.stdout, format, args...)
	return err
}
func (a *app) command(use, short string, validate cobra.PositionalArgs, run func(context.Context, []string) error) *cobra.Command {
	return &cobra.Command{Use: use, Short: short, Args: validate, RunE: func(cmd *cobra.Command, args []string) error {
		a.started = true
		if cmd.Name() != "config" && cmd.Parent().Name() != "config" && cmd.Name() != "version" {
			var err error
			a.client, err = a.connect(cmd.Context(), cmd.Name() == "login")
			if err != nil {
				return err
			}
		}
		return run(cmd.Context(), args)
	}}
}
func Run(ctx context.Context, args []string, in io.Reader, out, stderr io.Writer) int {
	a := &app{input: bufio.NewReader(in), stdout: out, stderr: stderr}
	root := &cobra.Command{Use: "pikpakdriver", Short: "PikPak 网盘命令行工具", Version: version, SilenceUsage: true, SilenceErrors: true}
	root.SetArgs(args)
	root.SetOut(out)
	root.SetErr(stderr)
	root.SetIn(in)
	root.CompletionOptions.HiddenDefaultCmd = true
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	flags := root.PersistentFlags()
	flags.StringVar(&a.file, "config", filepath.Join(home, ".pikpakdriver", "config.json"), "配置文件路径")
	flags.StringVar(&a.profile, "profile", "", "指定账号（默认 main，可用 config use 切换）")
	flags.BoolVar(&a.json, "json", false, "输出 115driver 风格的 JSON")
	flags.BoolVar(&a.noRetry, "no-retry", false, "认证失败时不刷新令牌、不重试请求")
	root.AddCommand(a.command("version", "显示版本", cobra.NoArgs, func(context.Context, []string) error {
		return a.success(obj{"version": version}, "pikpakdriver %s\n", version)
	}))
	a.accountCommands(root)
	a.fileCommands(root)
	a.transferCommands(root)
	a.offlineCommands(root)
	err = root.ExecuteContext(ctx)
	if err == nil {
		return 0
	}
	code := 1
	switch {
	case !a.started || errors.Is(err, errUsage):
		code = 5
	case errors.Is(err, pikpak.ErrNetwork) || errors.Is(err, context.DeadlineExceeded):
		code = 4
	case errors.Is(err, pikpak.ErrAuth):
		code = 2
	case errors.Is(err, pikpak.ErrNotFound):
		code = 3
	}
	if !a.started && !flags.Changed("json") {
		for _, s := range args {
			if s == "--" {
				break
			}
			if s == "--json" || s == "--json=true" {
				a.json = true
			}
		}
	}
	if a.json {
		result := obj{"success": false, "error": err.Error(), "code": code}
		if a.partial != nil {
			result["data"] = a.partial
		}
		_ = json.NewEncoder(out).Encode(result)
	} else {
		fmt.Fprintln(stderr, "错误:", err)
	}
	return code
}
func safe(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '�'
		}
		return r
	}, s)
}
func fileData(f pikpak.File) obj {
	return obj{"file_id": f.ID, "parent_id": f.Parent, "name": f.Name, "is_dir": f.IsDir(), "size": f.Bytes(), "update_time": f.Modified, "create_time": f.Created, "gcid": f.Hash}
}
func (a *app) fileCommands(root *cobra.Command) {
	var offset, limit int
	var long, parents, force bool
	ls := a.command("ls [remote_path]", "列出目录", cobra.MaximumNArgs(1), func(ctx context.Context, args []string) error {
		if limit < 1 || limit > 500 || offset < 0 {
			return usage("limit 必须为 1–500，offset 不能为负")
		}
		p := "/"
		if len(args) > 0 {
			p = args[0]
		}
		id, err := a.client.Dir(ctx, p)
		if err != nil {
			return err
		}
		files, more, err := a.client.List(ctx, id, offset, limit)
		if err != nil {
			return err
		}
		rows := make([]obj, 0, len(files))
		var text strings.Builder
		for _, f := range files {
			rows = append(rows, fileData(f))
			name := safe(f.Name)
			if f.IsDir() {
				name += "/"
			}
			if long {
				fmt.Fprintf(&text, "%s\t%12d\t%s\t", safe(f.ID), f.Bytes(), safe(f.Modified))
			}
			fmt.Fprintln(&text, name)
		}
		next := offset + len(files)
		if more && !a.json {
			fmt.Fprintf(a.stderr, "下一页：--offset %d\n", next)
		}
		return a.success(obj{"path": p, "files": rows, "has_more": more, "next_offset": next, "limit": limit, "offset": offset}, "%s", text.String())
	})
	ls.Flags().BoolVarP(&long, "long", "l", false, "显示 ID、大小和修改时间")
	ls.Flags().IntVar(&limit, "limit", 100, "返回数量（1–500）")
	ls.Flags().IntVar(&offset, "offset", 0, "跳过条数")
	root.AddCommand(ls, a.command("stat <remote_path>", "查看文件或目录详情", cobra.ExactArgs(1), func(ctx context.Context, args []string) error {
		f, err := a.client.Resolve(ctx, args[0])
		if err != nil {
			return err
		}
		return a.success(fileData(f), "名称：%s\nID：%s\n类型：%s\n大小：%d\n修改：%s\nGCID：%s\n", safe(f.Name), f.ID, f.Kind, f.Bytes(), f.Modified, f.Hash)
	}))
	mkdir := a.command("mkdir <remote_path>", "新建目录", cobra.ExactArgs(1), func(ctx context.Context, args []string) error {
		id, err := a.client.Mkdir(ctx, args[0], parents)
		if err != nil {
			return err
		}
		return a.success(obj{"file_id": id, "path": args[0]}, "%s\t%s\n", id, args[0])
	})
	mkdir.Flags().BoolVarP(&parents, "parents", "p", false, "递归创建父目录，允许已存在")
	root.AddCommand(mkdir)
	for _, spec := range []struct{ op, target, desc string }{{"mv", "destination_dir", "移动到目录"}, {"cp", "destination_dir", "复制到目录"}, {"rename", "new_name", "重命名"}} {
		root.AddCommand(a.command(spec.op+" <source_path> <"+spec.target+">", spec.desc, cobra.ExactArgs(2), func(ctx context.Context, args []string) error {
			if err := a.client.Change(ctx, spec.op, args[0], args[1]); err != nil {
				return err
			}
			return a.success(obj{"source": args[0], "target": args[1]}, "已提交：%s → %s\n", args[0], args[1])
		}))
	}
	rm := a.command("rm <remote_path>", "移到回收站，不永久删除", cobra.ExactArgs(1), func(ctx context.Context, args []string) error {
		f, err := a.client.Resolve(ctx, args[0])
		if err != nil {
			return err
		}
		if f.ID == "" {
			return usage("不允许删除根目录")
		}
		if f.IsDir() && !force {
			if a.json {
				return usage("删除目录需明确指定 -f")
			}
			fmt.Fprintf(a.stderr, "将目录 %q 及其内容移到回收站？[y/N] ", f.Name)
			answer, err := a.input.ReadString('\n')
			if err != nil || !strings.EqualFold(strings.TrimSpace(answer), "y") {
				return errors.New("已取消")
			}
		}
		if err = a.client.Trash(ctx, f); err != nil {
			return err
		}
		return a.success(fileData(f), "已移到回收站：%s\n", safe(f.Name))
	})
	rm.Flags().BoolVarP(&force, "force", "f", false, "跳过目录确认")
	root.AddCommand(rm)
	var start string
	var maxDirs, n int
	search := a.command("search <keyword>", "按名称递归搜索（逐目录查询）", cobra.ExactArgs(1), func(ctx context.Context, args []string) error {
		matches, truncated, err := a.client.Search(ctx, start, args[0], n, maxDirs)
		if err != nil {
			return err
		}
		rows := []obj{}
		var text strings.Builder
		for _, m := range matches {
			row := fileData(m.File)
			row["path"] = m.Path
			rows = append(rows, row)
			fmt.Fprintf(&text, "%s\t%s\n", m.File.ID, safe(m.Path))
		}
		if truncated && !a.json {
			fmt.Fprintln(a.stderr, "已达到目录或结果上限，可能还有更多匹配项")
		}
		return a.success(obj{"files": rows, "truncated": truncated}, "%s", text.String())
	})
	search.Flags().StringVarP(&start, "dir", "d", "/", "起始目录")
	search.Flags().IntVar(&n, "limit", 30, "最多返回条数")
	search.Flags().IntVar(&maxDirs, "max-dirs", 100, "最多访问目录数")
	root.AddCommand(search)
}

func (a *app) transferCommands(root *cobra.Command) {
	var timeout time.Duration
	download := a.command("download <remote_path> <local_path>", "下载到现有目录或新文件，不覆盖", cobra.ExactArgs(2), func(ctx context.Context, args []string) error {
		if timeout < 0 {
			return usage("timeout 不能为负")
		}
		if timeout > 0 {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, timeout)
			defer cancel()
		}
		dest, err := a.client.Download(ctx, args[0], args[1])
		if err != nil {
			return err
		}
		return a.success(obj{"local_path": dest}, "已下载：%s\n", dest)
	})
	download.Flags().DurationVar(&timeout, "timeout", 2*time.Hour, "下载总超时，0 不限制")
	root.AddCommand(download, a.command("link <remote_path>", "获取临时原文件直链", cobra.ExactArgs(1), func(ctx context.Context, args []string) error {
		f, err := a.client.Original(ctx, args[0])
		if err != nil {
			return err
		}
		return a.success(obj{"url": f.Link}, "%s\n", f.Link)
	}), a.command("upload <local_path>... <remote_dir>", "上传文件或目录到已有远端目录", cobra.MinimumNArgs(2), func(ctx context.Context, args []string) error {
		done, err := a.client.Upload(ctx, args[:len(args)-1], args[len(args)-1])
		if err != nil {
			a.partial = obj{"uploaded": done}
			return fmt.Errorf("已完成 %d 个文件: %w", len(done), err)
		}
		return a.success(obj{"uploaded": done}, "已上传 %d 个文件\n", len(done))
	}))
}
func (a *app) offlineCommands(root *cobra.Command) {
	offline := &cobra.Command{Use: "offline", Short: "管理云端离线下载"}
	var dir, name string
	add := a.command("add <url>", "添加 HTTP(S) 或 magnet 任务", cobra.ExactArgs(1), func(ctx context.Context, args []string) error {
		t, err := a.client.AddTask(ctx, args[0], dir, name)
		if err != nil {
			return err
		}
		return a.success(t, "已添加：%s\n", t.ID)
	})
	add.Flags().StringVarP(&dir, "dir", "d", "/", "目标目录")
	add.Flags().StringVar(&name, "name", "", "文件名")
	offline.AddCommand(add, a.command("list", "列出离线任务", cobra.NoArgs, func(ctx context.Context, _ []string) error {
		tasks, err := a.client.Tasks(ctx)
		if err != nil {
			return err
		}
		var text strings.Builder
		for _, t := range tasks {
			n := t.FileName
			if n == "" {
				n = t.Name
			}
			fmt.Fprintf(&text, "%s\t%s\t%d%%\t%s\n", t.ID, strings.TrimPrefix(t.Phase, "PHASE_TYPE_"), t.Progress, safe(n))
		}
		return a.success(obj{"tasks": tasks}, "%s", text.String())
	}), a.command("rm <task_id>", "删除单个任务，保留网盘文件", cobra.ExactArgs(1), func(ctx context.Context, args []string) error {
		if err := a.client.RemoveTask(ctx, args[0]); err != nil {
			return err
		}
		return a.success(obj{"task_id": args[0]}, "已移除任务：%s\n", args[0])
	}))
	root.AddCommand(offline)
}
