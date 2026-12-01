package cmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

// nativeDirCLI talks to one running server over its authenticated REST API.
// Every command is exactly one HTTP request; the CLI never opens the database,
// starts a second daemon, or touches the WebGUI-only endpoints.
// nativeDirCLI 通过服务端已认证的 REST API 通信。每条命令只发一次 HTTP 请求；
// CLI 不打开数据库、不启动第二个守护进程，也不依赖 WebGUI 专用端点。
type nativeDirCLI struct {
	Server     string
	Token      string
	JSON       bool
	HTTPClient *http.Client
}

func (c *nativeDirCLI) client(timeout time.Duration) *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: timeout}
}

const (
	nativeDirCLIServerEnv = "FNS_SERVER"
	nativeDirCLITokenEnv  = "FNS_TOKEN"
)

func addNativeDirFlags(cmd *cobra.Command, cli *nativeDirCLI) {
	cmd.PersistentFlags().StringVar(&cli.Server, "server", os.Getenv(nativeDirCLIServerEnv), "Server base URL (env "+nativeDirCLIServerEnv+")")
	cmd.PersistentFlags().StringVar(&cli.Token, "token", os.Getenv(nativeDirCLITokenEnv), "Admin user token (env "+nativeDirCLITokenEnv+"; prefer the env var)")
	cmd.PersistentFlags().BoolVar(&cli.JSON, "json", false, "Print the raw JSON response")
}

func (c *nativeDirCLI) baseURL() (string, error) {
	server := strings.TrimRight(strings.TrimSpace(c.Server), "/")
	if server == "" {
		return "", fmt.Errorf("server URL is required: pass --server or set %s", nativeDirCLIServerEnv)
	}
	parsed, err := url.Parse(server)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid server URL %q", server)
	}
	return server, nil
}

type nativeDirEnvelope struct {
	Code    int             `json:"code"`
	Status  bool            `json:"status"`
	Message json.RawMessage `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func (c *nativeDirCLI) request(method, path string, query url.Values, body io.Reader, contentType string) (*nativeDirEnvelope, []byte, error) {
	base, err := c.baseURL()
	if err != nil {
		return nil, nil, err
	}
	token := strings.TrimSpace(c.Token)
	if token == "" {
		return nil, nil, fmt.Errorf("admin token is required: pass --token or set %s", nativeDirCLITokenEnv)
	}
	endpoint := base + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}
	req, err := http.NewRequest(method, endpoint, body)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.client(60 * time.Second).Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("%s %s failed: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, err
	}
	var envelope nativeDirEnvelope
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return nil, raw, fmt.Errorf("server returned %d %s: %s", resp.StatusCode, http.StatusText(resp.StatusCode), truncateForCLI(string(raw), 300))
	}
	if resp.StatusCode >= 400 || envelope.Code < 1 || envelope.Code >= 300 || !envelope.Status {
		return nil, raw, fmt.Errorf("server rejected the request (http %d, code %d): %s", resp.StatusCode, envelope.Code, cliMessage(envelope.Message))
	}
	return &envelope, raw, nil
}

func cliMessage(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "no message"
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	return string(raw)
}

func truncateForCLI(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit] + "..."
}

func (c *nativeDirCLI) printResult(cmd *cobra.Command, envelope *nativeDirEnvelope, raw []byte) error {
	out := cmd.OutOrStdout()
	if c.JSON {
		_, err := fmt.Fprintln(out, string(bytes.TrimSpace(raw)))
		return err
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, envelope.Data, "", "  "); err != nil {
		_, err := fmt.Fprintln(out, string(envelope.Data))
		return err
	}
	_, err := fmt.Fprintln(out, pretty.String())
	return err
}

func newNativeDirCommand() *cobra.Command {
	return newNativeDirCommandWithCLI(&nativeDirCLI{})
}

func newNativeDirCommandWithCLI(cli *nativeDirCLI) *cobra.Command {
	if cli == nil {
		cli = &nativeDirCLI{}
	}
	parent := &cobra.Command{
		Use:   "native-dir",
		Short: "Manage the built-in native directory feature through the server API. // 通过服务端 API 管理内置本地目录功能。",
	}
	addNativeDirFlags(parent, cli)

	status := &cobra.Command{
		Use:   "status",
		Short: "Show the global switch, allowed roots and mappings. // 查看全局开关、允许根与映射。",
		RunE: func(cmd *cobra.Command, args []string) error {
			envelope, raw, err := cli.request(http.MethodGet, "/api/cli/native-directories", nil, nil, "")
			if err != nil {
				return err
			}
			return cli.printResult(cmd, envelope, raw)
		},
	}
	conflicts := &cobra.Command{
		Use:   "conflicts",
		Short: "List conflicts of one mapping. // 列出某个映射的冲突。",
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := cmd.Flags().GetUint64("id")
			if err != nil {
				return err
			}
			envelope, raw, err := cli.request(http.MethodGet, fmt.Sprintf("/api/cli/native-directories/%d/conflicts", id), nil, nil, "")
			if err != nil {
				return err
			}
			return cli.printResult(cmd, envelope, raw)
		},
	}
	conflicts.Flags().Uint64("id", 0, "Mapping ID")
	_ = conflicts.MarkFlagRequired("id")

	actionCommand := func(use, short, action string) *cobra.Command {
		cmd := &cobra.Command{
			Use:   use,
			Short: short,
			RunE: func(cmd *cobra.Command, args []string) error {
				id, err := cmd.Flags().GetUint64("id")
				if err != nil {
					return err
				}
				payload, _ := json.Marshal(map[string]string{"action": action})
				envelope, raw, err := cli.request(http.MethodPost, fmt.Sprintf("/api/cli/native-directories/%d/actions", id), nil, bytes.NewReader(payload), "application/json")
				if err != nil {
					return err
				}
				return cli.printResult(cmd, envelope, raw)
			},
		}
		cmd.Flags().Uint64("id", 0, "Mapping ID")
		_ = cmd.MarkFlagRequired("id")
		return cmd
	}

	resolve := &cobra.Command{
		Use:   "resolve",
		Short: "Resolve one conflict: keep_server|keep_local|keep_both|skip. // 处理一条冲突。",
		RunE: func(cmd *cobra.Command, args []string) error {
			id, _ := cmd.Flags().GetUint64("id")
			conflictID, _ := cmd.Flags().GetUint64("conflict")
			action, _ := cmd.Flags().GetString("action")
			payload, _ := json.Marshal(map[string]string{"action": action})
			envelope, raw, err := cli.request(http.MethodPost,
				fmt.Sprintf("/api/cli/native-directories/%d/conflicts/%d/actions", id, conflictID), nil, bytes.NewReader(payload), "application/json")
			if err != nil {
				return err
			}
			return cli.printResult(cmd, envelope, raw)
		},
	}
	resolve.Flags().Uint64("id", 0, "Mapping ID")
	resolve.Flags().Uint64("conflict", 0, "Conflict ID")
	resolve.Flags().String("action", "", "keep_server|keep_local|keep_both|skip")
	_ = resolve.MarkFlagRequired("id")
	_ = resolve.MarkFlagRequired("conflict")
	_ = resolve.MarkFlagRequired("action")

	parent.AddCommand(
		status,
		actionCommand("scan", "Read-only scan comparing local dir and vault. // 只读扫描本地目录与笔记库。", "scan"),
		actionCommand("adopt", "Record initial baseline from local dir and vault. // 基于本地目录与库建立初始基线。", "adopt"),
		actionCommand("enable", "Enable automatic directory synchronization. // 启用本地目录自动同步。", "enable"),
		actionCommand("disable", "Disable automatic directory synchronization (files kept). // 关闭自动同步（保留文件）。", "disable"),
		actionCommand("rescan", "Queue a full reconcile. // 排队执行一次全量对账。", "rescan"),
		actionCommand("pause", "Pause automatic reconciliation. // 暂停自动对账。", "pause"),
		actionCommand("resume", "Resume a paused mapping. // 恢复已暂停的映射。", "resume"),
		conflicts,
		resolve,
		newNativeDirNoteCommand(cli),
		newNativeDirFileCommand(cli),
	)
	return parent
}

func newNativeDirNoteCommand(cli *nativeDirCLI) *cobra.Command {
	note := &cobra.Command{Use: "note", Short: "Read or write one note. // 读取或写入单条笔记。"}
	get := &cobra.Command{
		Use:   "get",
		Short: "Fetch one note's content. // 获取单条笔记内容。",
		RunE: func(cmd *cobra.Command, args []string) error {
			vault, _ := cmd.Flags().GetString("vault")
			notePath, _ := cmd.Flags().GetString("path")
			out, _ := cmd.Flags().GetString("out")
			query := url.Values{"vault": {vault}, "path": {notePath}}
			envelope, raw, err := cli.request(http.MethodGet, "/api/note", query, nil, "")
			if err != nil {
				return err
			}
			if cli.JSON {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), string(bytes.TrimSpace(raw)))
				return err
			}
			var data struct {
				Content string `json:"content"`
			}
			if err := json.Unmarshal(envelope.Data, &data); err != nil {
				return err
			}
			if out != "" {
				return os.WriteFile(out, []byte(data.Content), 0o644)
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), data.Content)
			return err
		},
	}
	get.Flags().String("vault", "", "Vault name")
	get.Flags().String("path", "", "Note path")
	get.Flags().String("out", "", "Write content to this file instead of stdout")
	_ = get.MarkFlagRequired("vault")
	_ = get.MarkFlagRequired("path")

	put := &cobra.Command{
		Use:   "put",
		Short: "Create or overwrite one note from a file. // 用文件内容创建或覆盖单条笔记。",
		RunE: func(cmd *cobra.Command, args []string) error {
			vault, _ := cmd.Flags().GetString("vault")
			notePath, _ := cmd.Flags().GetString("path")
			file, _ := cmd.Flags().GetString("file")
			content, err := os.ReadFile(file)
			if err != nil {
				return err
			}
			payload, _ := json.Marshal(map[string]string{
				"vault":   vault,
				"path":    notePath,
				"content": string(content),
			})
			envelope, raw, err := cli.request(http.MethodPost, "/api/note", nil, bytes.NewReader(payload), "application/json")
			if err != nil {
				return err
			}
			return cli.printResult(cmd, envelope, raw)
		},
	}
	put.Flags().String("vault", "", "Vault name")
	put.Flags().String("path", "", "Note path")
	put.Flags().String("file", "", "Local file to upload")
	_ = put.MarkFlagRequired("vault")
	_ = put.MarkFlagRequired("path")
	_ = put.MarkFlagRequired("file")
	note.AddCommand(get, put)
	return note
}

func newNativeDirFileCommand(cli *nativeDirCLI) *cobra.Command {
	fileCmd := &cobra.Command{Use: "file", Short: "Read or write one attachment. // 读取或写入单个附件。"}
	get := &cobra.Command{
		Use:   "get",
		Short: "Download one attachment. // 下载单个附件。",
		RunE: func(cmd *cobra.Command, args []string) error {
			vault, _ := cmd.Flags().GetString("vault")
			filePath, _ := cmd.Flags().GetString("path")
			out, _ := cmd.Flags().GetString("out")
			if out == "" {
				return fmt.Errorf("--out is required for binary attachments")
			}
			if strings.TrimSpace(cli.Token) == "" {
				return fmt.Errorf("admin token is required: pass --token or set %s", nativeDirCLITokenEnv)
			}
			base, err := cli.baseURL()
			if err != nil {
				return err
			}
			query := url.Values{"vault": {vault}, "path": {filePath}}
			req, err := http.NewRequest(http.MethodGet, base+"/api/file?"+query.Encode(), nil)
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(cli.Token))
			resp, err := cli.client(5 * time.Minute).Do(req)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
				return fmt.Errorf("download failed: http %d: %s", resp.StatusCode, truncateForCLI(string(body), 300))
			}
			ct := strings.ToLower(resp.Header.Get("Content-Type"))
			if resp.Header.Get("ETag") == "" && strings.Contains(ct, "application/json") {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
				var envelope nativeDirEnvelope
				if jsonErr := json.Unmarshal(body, &envelope); jsonErr == nil && (!envelope.Status || envelope.Code < 1 || envelope.Code >= 300) {
					return fmt.Errorf("download failed (code %d): %s", envelope.Code, cliMessage(envelope.Message))
				}
				return fmt.Errorf("download returned unexpected JSON response: %s", truncateForCLI(string(body), 300))
			}
			tmp := out + ".part"
			dst, err := os.Create(tmp)
			if err != nil {
				return err
			}
			if _, err := io.Copy(dst, resp.Body); err != nil {
				dst.Close()
				os.Remove(tmp)
				return err
			}
			if err := dst.Close(); err != nil {
				os.Remove(tmp)
				return err
			}
			if err := os.Rename(tmp, out); err != nil {
				return err
			}
			if cli.JSON {
				summary, _ := json.Marshal(map[string]any{
					"vault": vault,
					"path":  filePath,
					"out":   out,
				})
				_, err := fmt.Fprintln(cmd.OutOrStdout(), string(summary))
				return err
			}
			return nil
		},
	}
	get.Flags().String("vault", "", "Vault name")
	get.Flags().String("path", "", "File path")
	get.Flags().String("out", "", "Local destination file")
	_ = get.MarkFlagRequired("vault")
	_ = get.MarkFlagRequired("path")

	put := &cobra.Command{
		Use:   "put",
		Short: "Upload one attachment. // 上传单个附件。",
		RunE: func(cmd *cobra.Command, args []string) error {
			vault, _ := cmd.Flags().GetString("vault")
			filePath, _ := cmd.Flags().GetString("path")
			local, _ := cmd.Flags().GetString("file")
			src, err := os.Open(local)
			if err != nil {
				return err
			}
			defer src.Close()
			var body bytes.Buffer
			writer := multipart.NewWriter(&body)
			if err := writer.WriteField("vault", vault); err != nil {
				return err
			}
			if err := writer.WriteField("path", filePath); err != nil {
				return err
			}
			part, err := writer.CreateFormFile("file", filepath.Base(local))
			if err != nil {
				return err
			}
			if _, err := io.Copy(part, src); err != nil {
				return err
			}
			if err := writer.Close(); err != nil {
				return err
			}
			envelope, raw, err := cli.request(http.MethodPost, "/api/file", nil, &body, writer.FormDataContentType())
			if err != nil {
				return err
			}
			return cli.printResult(cmd, envelope, raw)
		},
	}
	put.Flags().String("vault", "", "Vault name")
	put.Flags().String("path", "", "File path")
	put.Flags().String("file", "", "Local file to upload")
	_ = put.MarkFlagRequired("vault")
	_ = put.MarkFlagRequired("path")
	_ = put.MarkFlagRequired("file")
	fileCmd.AddCommand(get, put)
	return fileCmd
}

func init() {
	rootCmd.AddCommand(newNativeDirCommand())
}
