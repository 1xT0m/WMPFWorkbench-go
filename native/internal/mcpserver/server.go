package mcpserver

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"net/http"
	"strings"
	"time"
	"wmpfworkbench/contract"
	"wmpfworkbench/internal/core"
)

func result(value any, err error) *mcp.CallToolResult {
	if err != nil {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
	}
	raw, e := json.Marshal(value)
	if e != nil {
		return result(nil, errors.New("结果编码失败"))
	}
	var structured map[string]any
	if json.Unmarshal(raw, &structured) != nil {
		return result(nil, errors.New("工具结果必须是对象"))
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(raw)}}, StructuredContent: structured}
}
// shapeSearchTool rewrites the search tool's description and source enum for
// the current capability set. Without the sidecar the wechat option must not
// appear at all, so an agent never tries a source that cannot exist.
func shapeSearchTool(tool contract.Tool, wechatReady bool) contract.Tool {
	var raw map[string]any
	if json.Unmarshal(tool.InputSchema, &raw) != nil {
		return tool
	}
	props, _ := raw["properties"].(map[string]any)
	if props == nil {
		return tool
	}
	source, _ := props["source"].(map[string]any)
	if source == nil {
		return tool
	}
	if wechatReady {
		source["enum"] = []any{"wechat", "yyb", "offline", "online", "local"}
		source["default"] = "wechat"
		source["description"] = "wechat=微信同源接口（默认，需 wx-search.exe）；yyb/online=应用宝；offline/local=本机索引"
		tool.Description = "搜索微信小程序/小游戏，返回 appid 供查询详情或独立启动。\n\n" +
			"source 可选三种来源（不存在自动回退）：\n" +
			"  wechat  — 微信客户端同源接口（pcmsgchannel），结果与微信「搜索小程序」一致；默认来源。\n" +
			"  yyb     — 应用宝在线搜索（兼容旧值 online），使用当前登录的应用宝会话。\n" +
			"  offline — 只查本机已下载的包索引（兼容旧值 local），不联网。\n\n" +
			"【频率风险 · 必读】wechat 与 yyb 都是拿当前登录的真实账号去请求服务端，不是匿名接口。\n" +
			"不要连续调用、不要批量遍历关键词、不要在循环里逐个搜索试名称；\n" +
			"高频或大量请求可能触发服务端风控，导致账号被临时限制甚至影响正常使用。\n" +
			"请按需单次搜索，两次联网搜索之间保持数秒间隔；能用 offline 解决的不要联网。\n" +
			"相同关键词的结果会缓存到本地 SQLite（默认 10 分钟）。缓存条数不少于本次 limit 时直接复用\n" +
			"（返回 cached=true 与缓存年龄），不会请求服务端；请求更多条数时会重新获取并覆盖缓存。\n\n" +
			"limit 是本次返回的裁剪数量，不是服务端分页大小（微信接口固定最多 50 条）。\n" +
			"注意：launch 要求该 appid 本地已有包，或用 path 指定已存在的包文件；" +
			"在线搜索命中的 appid 不保证能直接独立启动。"
	} else {
		source["enum"] = []any{"yyb", "offline", "online", "local"}
		source["default"] = "yyb"
		source["description"] = "yyb/online=应用宝；offline/local=本机索引"
		tool.Description = "搜索微信小程序/小游戏，返回 appid 供查询详情或独立启动。\n\n" +
			"source 可选两种来源：\n" +
			"  yyb     — 应用宝在线搜索（兼容旧值 online），使用当前登录的应用宝会话；默认来源。\n" +
			"  offline — 只查本机已下载的包索引（兼容旧值 local），不联网。\n\n" +
			"【频率风险 · 必读】yyb 用当前登录的真实账号请求服务端，不是匿名接口。\n" +
			"不要连续调用或批量遍历关键词；高频请求可能触发风控，影响账号正常使用。\n" +
			"请按需单次搜索并保持间隔；本机索引能满足时优先用 offline。\n" +
			"相同关键词的结果会缓存到本地 SQLite（默认 10 分钟）。缓存条数不少于本次 limit 时直接复用\n" +
			"（返回 cached=true 与缓存年龄），不会请求服务端；请求更多条数时会重新获取并覆盖缓存。\n\n" +
			"limit 是本次返回的裁剪数量，不是服务端分页大小。\n" +
			"注意：launch 要求该 appid 本地已有包，或用 path 指定已存在的包文件；" +
			"在线搜索命中的 appid 不保证能直接独立启动。"
	}
	if encoded, err := json.Marshal(raw); err == nil {
		tool.InputSchema = encoded
	}
	return tool
}

func retired(name string) string {
	switch name {
	case "source_export", "dump_source", "dump_source_via_cdp":
		return "Tool retired; refresh tools/list. Use decrypt_wxapkg for package source, get_app_detail/index for local materials, cdp_scripts for reported scripts."
	case "sdk_abi_notes", "xweb_relay_contract", "netlog_trigger_spec":
		return "Reference moved to MCP resources; refresh resources/list"
	case "search_local_mini_programs", "rebuild_index", "browse_indexed", "index_stats", "list_packages", "host_status", "runtime_sessions", "list_running", "cdp_enable", "cdp_get_script_source", "netlog_find_existing", "netlog_summarize", "netlog_api_surface":
		return "Tool retired; refresh tools/list"
	}
	return ""
}
func New(c *core.Service) (*mcp.Server, error) {
	tools, resources, err := contract.Catalog()
	if err != nil {
		return nil, err
	}
	// The wechat source only exists when the optional sidecar is installed.
	wechatReady := c != nil && c.WechatSearchAvailable()
	s := mcp.NewServer(&mcp.Implementation{Name: "wmpf", Version: "0.1.0-native"}, &mcp.ServerOptions{HasTools: true, HasResources: true})
	for _, frozen := range tools {
		tool := frozen
		if tool.Name == "search_mini_programs" {
			tool = shapeSearchTool(tool, wechatReady)
		}
		var schema jsonschema.Schema
		if err = json.Unmarshal(tool.InputSchema, &schema); err != nil {
			return nil, err
		}
		resolved, err := schema.Resolve(nil)
		if err != nil {
			return nil, err
		}
		s.AddTool(&mcp.Tool{Name: tool.Name, Description: tool.Description, InputSchema: tool.InputSchema}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			var args map[string]any
			raw := req.Params.Arguments
			if len(raw) == 0 {
				raw = []byte("{}")
			}
			if json.Unmarshal(raw, &args) != nil || args == nil {
				return result(nil, errors.New("arguments 必须是对象")), nil
			}
			if err := resolved.Validate(args); err != nil {
				return result(nil, errors.New("工具参数类型、必填字段或枚举值不正确")), nil
			}
			// Apply the frozen defaults without re-inferring a schema from Go structs.
			var data map[string]any
			json.Unmarshal(tool.InputSchema, &data)
			props, _ := data["properties"].(map[string]any)
			for key, v := range props {
				if _, exists := args[key]; !exists {
					if p, ok := v.(map[string]any); ok {
						if value, ok := p["default"]; ok {
							args[key] = value
						}
					}
				}
			}
			// All tools return promptly: export_mini_program only enqueues a
			// task and export_status is a quick poll, so no long special-case.
			ctx, cancel := context.WithTimeout(ctx, 100*time.Second)
			defer cancel()
			value, err := c.Call(ctx, tool.Name, args)
			return result(value, err), nil
		})
	}
	for _, entry := range resources {
		r := entry
		s.AddResource(&mcp.Resource{Name: r.Name, URI: r.URI, Title: r.Title, Description: r.Description, MIMEType: r.MIMEType}, func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			value, err := c.Resource(r.URI)
			if err != nil {
				return nil, err
			}
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: r.URI, MIMEType: r.MIMEType, Text: string(raw)}}}, nil
		})
	}
	s.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if method == "tools/call" {
				call, ok := req.(*mcp.CallToolRequest)
				if !ok {
					return nil, errors.New("invalid tools/call")
				}
				if message := retired(call.Params.Name); message != "" {
					return result(nil, errors.New(message)), nil
				}
				if !c.Config.Enabled(call.Params.Name) {
					return result(nil, errors.New("Tool disabled by desktop configuration: "+call.Params.Name)), nil
				}
			}
			value, err := next(ctx, method, req)
			if method == "tools/list" && err == nil {
				if list, ok := value.(*mcp.ListToolsResult); ok {
					filtered := []*mcp.Tool{}
					for _, tool := range list.Tools {
						if c.Config.Enabled(tool.Name) {
							filtered = append(filtered, tool)
						}
					}
					copy := *list
					copy.Tools = filtered
					return &copy, nil
				}
			}
			return value, err
		}
	})
	return s, nil
}
func HTTP(c *core.Service, s *mcp.Server, token string, shutdown func()) (http.Handler, error) {
	if strings.TrimSpace(token) == "" {
		return nil, errors.New("desktop MCP access token missing")
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, nil))
	write := func(w http.ResponseWriter, value any) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(value)
	}
	mux.HandleFunc("GET /console/health", func(w http.ResponseWriter, r *http.Request) {
		tools, _, _ := contract.Catalog()
		count := 0
		for _, t := range tools {
			if c.Config.Enabled(t.Name) {
				count++
			}
		}
		write(w, map[string]any{"ok": true, "tools": count, "service": "wmpf-console"})
	})
	mux.HandleFunc("GET /console/tools", func(w http.ResponseWriter, r *http.Request) {
		tools, _, _ := contract.Catalog()
		rows := []any{}
		for _, t := range tools {
			rows = append(rows, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.InputSchema, "enabled": c.Config.Enabled(t.Name)})
		}
		write(w, map[string]any{"tools": rows})
	})
	mux.HandleFunc("GET /console/sessions", func(w http.ResponseWriter, r *http.Request) { write(w, map[string]any{"sessions": c.Sessions()}) })
	mux.HandleFunc("POST /console/shutdown", func(w http.ResponseWriter, r *http.Request) {
		write(w, map[string]any{"stopping": true})
		if shutdown != nil {
			go shutdown()
		}
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(401)
			json.NewEncoder(w).Encode(map[string]any{"error": "unauthorized"})
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}
