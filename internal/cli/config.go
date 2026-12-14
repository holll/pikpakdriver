package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/gofrs/flock"
	"github.com/holll/pikpakdriver/pkg/pikpak"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type config struct {
	Default  string                    `json:"default"`
	Profiles map[string]pikpak.Session `json:"profiles"`
}

func load(file string) (config, error) {
	var cfg config
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return config{Default: "main", Profiles: map[string]pikpak.Session{}}, nil
	}
	if err != nil {
		return cfg, err
	}
	if err = json.Unmarshal(data, &cfg); err != nil {
		return cfg, fmt.Errorf("读取配置: %w", err)
	}
	if cfg.Profiles == nil || cfg.Default == "" {
		return cfg, errors.New("配置格式错误")
	}
	return cfg, nil
}

// Serialize short read-modify-write transactions, not entire file transfers.
func update(ctx context.Context, file string, change func(*config) error) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	lock := flock.New(file + ".lock")
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ok, err := lock.TryLockContext(ctx, 40*time.Millisecond)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("无法锁定配置")
	}
	defer lock.Unlock()
	cfg, err := load(file)
	if err != nil {
		return err
	}
	if err = change(&cfg); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".pikpak-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), file)
}
func (a *app) connect(ctx context.Context, login bool) (*pikpak.Client, error) {
	cfg, err := load(a.file)
	if err != nil {
		return nil, err
	}
	if a.profile == "" {
		a.profile = cfg.Default
	}
	old, exists := cfg.Profiles[a.profile]
	if !login && !exists {
		return nil, fmt.Errorf("%w: 配置 %q 未登录，请执行 pikpakdriver login", pikpak.ErrAuth, a.profile)
	}
	current := old
	// Legacy profiles and responses without a TTL have no reliable cross-process
	// lifetime. Keep old intact for the compare-and-swap on save.
	if current.CaptchaExpiresAt == 0 {
		current.Captcha = ""
	}
	if login {
		current = pikpak.Session{Device: old.Device, Refresh: strings.TrimSpace(os.Getenv("PIKPAK_REFRESH_TOKEN"))}
	}
	rt, err := proxyTransport(os.Getenv("PIKPAKDRIVER_PROXY"))
	if err != nil {
		return nil, err
	}
	client := pikpak.NewWithTransport(current, func(s pikpak.Session) error {
		err := update(ctx, a.file, func(cfg *config) error {
			if cfg.Profiles[a.profile] != old {
				return errors.New("会话已被其他进程更新，请重试")
			}
			cfg.Profiles[a.profile] = s
			return nil
		})
		if err == nil {
			old = s
		}
		return err
	}, rt)
	client.NoRetry = a.noRetry
	if !a.json && term.IsTerminal(int(os.Stdin.Fd())) {
		client.Verify = func(ctx context.Context, link string) error {
			fmt.Fprintf(a.stderr, "请在浏览器打开验证链接，完成后按回车（请勿分享此链接）：\n%s\n", link)
			if _, err := a.input.ReadString('\n'); err != nil {
				return err
			}
			return ctx.Err()
		}
	}
	return client, nil
}
func (a *app) accountCommands(root *cobra.Command) {
	var email string
	login := a.command("login", "登录并保存会话（邮箱密码或 PIKPAK_REFRESH_TOKEN）", cobra.NoArgs, func(ctx context.Context, args []string) error {
		token := strings.TrimSpace(os.Getenv("PIKPAK_REFRESH_TOKEN"))
		var err error
		if token != "" {
			if email != "" || os.Getenv("PIKPAK_PASSWORD") != "" {
				return usage("请只选择一种登录方式")
			}
			err = a.client.Refresh(ctx)
		} else {
			if email == "" {
				email = os.Getenv("PIKPAK_EMAIL")
			}
			pw := os.Getenv("PIKPAK_PASSWORD")
			if (email == "" || pw == "") && (!term.IsTerminal(int(os.Stdin.Fd())) || a.json) {
				return usage("非交互模式请设置 PIKPAK_EMAIL 和 PIKPAK_PASSWORD，或 PIKPAK_REFRESH_TOKEN")
			}
			if email == "" {
				fmt.Fprint(a.stderr, "PikPak 邮箱: ")
				email, err = a.input.ReadString('\n')
				if err != nil {
					return err
				}
			}
			if pw == "" {
				fmt.Fprint(a.stderr, "密码: ")
				b, e := term.ReadPassword(int(os.Stdin.Fd()))
				fmt.Fprintln(a.stderr)
				if e != nil {
					return e
				}
				pw = string(b)
			}
			err = a.client.SignIn(ctx, strings.TrimSpace(email), pw)
		}
		if err != nil {
			return err
		}
		return a.success(obj{"profile": a.profile}, "登录成功：%s\n", a.profile)
	})
	login.Flags().StringVar(&email, "email", "", "PikPak 登录邮箱")
	root.AddCommand(login)
	root.AddCommand(a.command("vip", "查看会员等级、状态和到期时间", cobra.NoArgs, func(ctx context.Context, _ []string) error {
		v, err := a.client.VIP(ctx)
		if err != nil {
			return err
		}
		return a.success(v, "会员类型：%s\n状态：%s\n到期：%s\n", safe(v.Type), safe(v.Status), safe(v.Expire))
	}))
	root.AddCommand(a.command("whoami", "查询当前账号", cobra.NoArgs, func(ctx context.Context, _ []string) error {
		me, err := a.client.Me(ctx)
		if err != nil {
			return err
		}
		return a.success(me, "%s  %s  %s\n", me.ID, me.Email, me.Name)
	}), a.command("info", "查看空间用量（字节）", cobra.NoArgs, func(ctx context.Context, _ []string) error {
		q, err := a.client.Space(ctx)
		if err != nil {
			return err
		}
		return a.success(q, "已使用 %s / %s 字节，回收站 %s 字节\n", q.Usage.String(), q.Limit.String(), q.Trash.String())
	}))
	show := func(ctx context.Context, _ []string) error {
		cfg, err := load(a.file)
		if err != nil {
			return err
		}
		names := []string{}
		for name := range cfg.Profiles {
			names = append(names, name)
		}
		sort.Strings(names)
		selected := a.profile
		if selected == "" {
			selected = cfg.Default
		}
		return a.success(obj{"config": a.file, "default": cfg.Default, "profile": selected, "profiles": names}, "配置：%s\n默认：%s\n当前：%s\n已登录：%s\n", a.file, cfg.Default, selected, strings.Join(names, ", "))
	}
	conf := a.command("config", "查看配置（隐藏令牌）", cobra.NoArgs, show)
	conf.AddCommand(a.command("list", "列出配置", cobra.NoArgs, show), a.command("use <profile>", "切换默认账号", cobra.ExactArgs(1), func(ctx context.Context, args []string) error {
		name := args[0]
		err := update(ctx, a.file, func(cfg *config) error {
			if _, ok := cfg.Profiles[name]; !ok {
				return fmt.Errorf("配置不存在: %s", name)
			}
			cfg.Default = name
			return nil
		})
		if err != nil {
			return err
		}
		return a.success(obj{"default": name}, "默认账号：%s\n", name)
	}))
	root.AddCommand(conf)
}
