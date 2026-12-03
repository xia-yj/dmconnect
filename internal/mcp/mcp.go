// Package mcp 实现 stdio 传输的 MCP 服务：每行一条 JSON-RPC 2.0 消息，stdout 只写协议消息。
//
// 默认只读：SQL 只允许查询语句，并在事务里执行后回滚。--allow-write 允许写入，
// --full-access 连 DROP、TRUNCATE、不带 WHERE 的 DELETE/UPDATE 等危险语句也放行。
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"dmconnect/internal/apperr"
	"dmconnect/internal/backend"
	"dmconnect/internal/dm"
	"dmconnect/internal/store"
)

const latestProtocol = "2025-06-18"

var protocols = map[string]bool{"2024-11-05": true, "2025-03-26": true, "2025-06-18": true, "2025-11-25": true}

const instructions = "使用“达梦连接工具”桌面端里已保存的达梦数据库连接。先用 list_connections 查看连接和当前权限级别，" +
	"connection 参数可以填连接名称或 ID。连接需要在桌面端勾选“记住密码”。" +
	"用 list_schemas → list_objects → describe_object 了解结构，再用 execute_sql 查询。"

type access string

const (
	readOnly   access = "READ_ONLY"
	write      access = "WRITE"
	fullAccess access = "FULL"
)

type server struct {
	service *backend.Service
	store   *store.Store
	access  access
	outMu   sync.Mutex
	out     *bufio.Writer
}

func envTrue(name string) bool {
	value := strings.ToLower(strings.TrimSpace(os.Getenv(name)))
	return value == "1" || value == "true" || value == "yes"
}

// Run 从 stdin 读请求，直到输入结束。
func Run(args []string) error {
	level := readOnly
	if envTrue("DMCONNECT_MCP_ALLOW_WRITE") {
		level = write
	}
	if envTrue("DMCONNECT_MCP_FULL_ACCESS") {
		level = fullAccess
	}
	for _, arg := range args {
		switch arg {
		case "--allow-write":
			if level == readOnly {
				level = write
			}
		case "--full-access":
			level = fullAccess
		default:
			return fmt.Errorf("未知参数：%s（可用 --allow-write、--full-access）", arg)
		}
	}
	st, err := store.Open()
	if err != nil {
		return err
	}
	s := &server{service: backend.New(st, false), store: st, access: level, out: bufio.NewWriter(os.Stdout)}
	defer s.service.CloseAll()
	return s.serve(os.Stdin)
}

func (s *server) serve(input io.Reader) error {
	reader := bufio.NewReaderSize(input, 1<<20)
	// 客户端可能并发调用多个工具，慢查询不应挡住 ping 和其他请求。
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for {
		line, err := reader.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			wg.Add(1)
			slots <- struct{}{}
			go func(line []byte) {
				defer wg.Done()
				defer func() { <-slots }()
				s.process(line)
			}(line)
		}
		if err == io.EOF {
			wg.Wait()
			return nil
		}
		if err != nil {
			wg.Wait()
			return err
		}
	}
}

type request struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type rpcError struct {
	code    int
	message string
}

func (e *rpcError) Error() string { return e.message }

func (s *server) process(line []byte) {
	var req request
	if err := json.Unmarshal(line, &req); err != nil {
		s.write(map[string]any{"jsonrpc": "2.0", "id": nil, "error": map[string]any{"code": -32700, "message": "Parse error"}})
		return
	}
	// 通知和客户端回给我们的响应都不需要回复。
	if len(req.ID) == 0 || string(req.ID) == "null" || req.Method == "" {
		return
	}
	var result any
	var err error
	switch req.Method {
	case "initialize":
		result = s.initialize(req.Params)
	case "ping":
		result = map[string]any{}
	case "tools/list":
		result = map[string]any{"tools": s.definitions()}
	case "tools/call":
		result, err = s.call(req.Params)
	default:
		err = &rpcError{-32601, "Method not found: " + req.Method}
	}
	if err != nil {
		var re *rpcError
		if !errors.As(err, &re) {
			re = &rpcError{-32603, "Internal error: " + err.Error()}
		}
		s.write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": re.code, "message": re.message}})
		return
	}
	s.write(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
}

func (s *server) write(value any) {
	data, err := json.Marshal(value)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	s.out.Write(data)
	s.out.WriteByte('\n')
	s.out.Flush()
}

func (s *server) initialize(params json.RawMessage) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(params, &p)
	version := latestProtocol
	if protocols[p.ProtocolVersion] {
		version = p.ProtocolVersion
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{"tools": map[string]any{}},
		"serverInfo":      map[string]any{"name": "dm-connect", "title": "达梦连接工具", "version": backend.Version},
		"instructions":    instructions,
	}
}

// ---- 工具定义 ----

type schema map[string]any

func str(description string) schema { return schema{"type": "string", "description": description} }
func integer(description string) schema {
	return schema{"type": "integer", "description": description}
}
func enum(description string, values ...string) schema {
	return schema{"type": "string", "description": description, "enum": values}
}

var kinds = []string{"TABLE", "VIEW", "SEQUENCE", "PROCEDURE", "FUNCTION", "TRIGGER"}

func tool(name, description string, readOnlyHint bool, properties schema, required ...string) schema {
	input := schema{"type": "object", "properties": properties}
	if len(required) > 0 {
		input["required"] = required
	}
	return schema{"name": name, "description": description, "inputSchema": input,
		"annotations": schema{"readOnlyHint": readOnlyHint, "destructiveHint": !readOnlyHint, "openWorldHint": false}}
}

func (s *server) definitions() []schema {
	connection := str("连接名称或连接 ID，见 list_connections")
	executeDescription := map[access]string{
		fullAccess: "执行任意 SQL（多条用分号分隔，自动提交）。当前为完全权限：DROP、TRUNCATE、不带 WHERE 的 DELETE/UPDATE 等也会直接执行，执行前请确认。",
		write:      "执行 SQL（多条用分号分隔，自动提交）。DROP、TRUNCATE、ALTER、GRANT、REVOKE 和不带 WHERE 的 DELETE/UPDATE 会被拒绝，这类语句请在桌面端执行。",
		readOnly:   "执行只读 SQL 查询（SELECT、WITH、SHOW、DESC、EXPLAIN），多条用分号分隔。当前为只读模式：写语句会被拒绝，查询在事务里执行后回滚。",
	}[s.access]
	return []schema{
		tool("list_connections", "列出达梦连接工具里保存的全部连接（不含密码），以及当前权限级别。", true, schema{}),
		tool("list_schemas", "连接数据库并列出模式。", true, schema{"connection": connection}, "connection"),
		tool("list_objects", "列出某个模式下的对象名称和注释。", true, schema{
			"connection": connection,
			"schema":     str("模式名，见 list_schemas"),
			"kind":       enum("对象类型，默认 TABLE", kinds...),
			"keyword":    str("可选，按名称或注释模糊过滤（不区分大小写）"),
		}, "connection", "schema"),
		tool("describe_object", "查看对象结构：表返回列、约束、索引和 DDL，其他对象返回 DDL。", true, schema{
			"connection": connection,
			"schema":     str("模式名"),
			"name":       str("对象名"),
			"kind":       enum("对象类型，默认 TABLE", kinds...),
		}, "connection", "schema", "name"),
		tool("preview_table", "分页预览表数据，可按列做 = 或 LIKE 筛选。", true, schema{
			"connection": connection,
			"schema":     str("模式名"),
			"name":       str("表名"),
			"page":       integer("页码，从 1 开始，默认 1"),
			"pageSize":   integer("每页行数，默认 20，最大 100"),
			"filters": schema{"type": "array", "description": "可选筛选条件，最多 10 个，条件之间为 AND",
				"items": schema{"type": "object", "properties": schema{
					"column":   str("列名"),
					"operator": enum("比较方式", "=", "LIKE"),
					"value":    str("比较值"),
				}, "required": []string{"column", "value"}}},
		}, "connection", "schema", "name"),
		tool("execute_sql", executeDescription, s.access == readOnly, schema{
			"connection": connection,
			"sql":        str("要执行的 SQL"),
			"maxRows":    integer("每个结果集最多返回行数，按 100（默认）、1000、5000 三档向上取整"),
		}, "connection", "sql"),
	}
}

// ---- 工具调用 ----

type arguments map[string]any

func (a arguments) text(name string) string {
	if value, ok := a[name].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func (a arguments) required(name string) (string, error) {
	if value := a.text(name); value != "" {
		return value, nil
	}
	return "", apperr.New("INVALID_ARGUMENT", "缺少参数：%s", name)
}

func (a arguments) integer(name string, fallback int) int {
	if value, ok := a[name].(float64); ok {
		return int(value)
	}
	return fallback
}

func textResult(text string, isError bool) map[string]any {
	return map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}, "isError": isError}
}

func (s *server) call(params json.RawMessage) (any, error) {
	var p struct {
		Name      string    `json:"name"`
		Arguments arguments `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{-32602, "Invalid params"}
	}
	if p.Arguments == nil {
		p.Arguments = arguments{}
	}
	ctx := context.Background()
	var result any
	var err error
	switch p.Name {
	case "list_connections":
		result, err = s.listConnections()
	case "list_schemas":
		result, err = s.listSchemas(ctx, p.Arguments)
	case "list_objects":
		result, err = s.listObjects(ctx, p.Arguments)
	case "describe_object":
		result, err = s.describeObject(ctx, p.Arguments)
	case "preview_table":
		result, err = s.previewTable(ctx, p.Arguments)
	case "execute_sql":
		result, err = s.executeSQL(ctx, p.Arguments)
	default:
		return nil, &rpcError{-32602, "未知工具：" + p.Name}
	}
	if err != nil {
		e := apperr.As(err)
		message := e.Message
		if statements, ok := e.Data.([]string); ok && len(statements) > 0 {
			message += "\n被拒绝的语句：\n" + strings.Join(statements, "\n")
		}
		return textResult(message, true), nil
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	return textResult(string(data), false), nil
}

func (s *server) handle(ctx context.Context, method string, params any) (any, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return s.service.Handle(ctx, method, raw)
}

// decodeInto 把 Handle 返回的结构转成 JSON 再解析，便于按字段读取。
func decodeInto[T any](value any) (T, error) {
	var target T
	data, err := json.Marshal(value)
	if err != nil {
		return target, err
	}
	return target, json.Unmarshal(data, &target)
}

func (s *server) listConnections() (any, error) {
	profiles, err := s.store.Profiles()
	if err != nil {
		return nil, err
	}
	connections := make([]map[string]any, 0, len(profiles))
	for _, p := range profiles {
		_, saved, _ := s.store.Secret(p.ID)
		connections = append(connections, map[string]any{"id": p.ID, "name": p.Name, "databaseType": "dm", "host": p.Host,
			"port": p.Port, "username": p.Username, "hasSavedPassword": saved})
	}
	return map[string]any{"readOnly": s.access == readOnly, "access": string(s.access), "connections": connections}, nil
}

// profileID 按 ID、名称、不区分大小写的名称依次查找连接，并确保已连接。
func (s *server) profileID(ctx context.Context, args arguments) (string, string, error) {
	key, err := args.required("connection")
	if err != nil {
		return "", "", err
	}
	profiles, err := s.store.Profiles()
	if err != nil {
		return "", "", err
	}
	var found *store.Profile
	for i := range profiles {
		if profiles[i].ID == key {
			found = &profiles[i]
		}
	}
	for i := range profiles {
		if found == nil && profiles[i].Name == key {
			found = &profiles[i]
		}
	}
	if found == nil {
		var similar []*store.Profile
		for i := range profiles {
			if strings.EqualFold(profiles[i].Name, key) {
				similar = append(similar, &profiles[i])
			}
		}
		if len(similar) == 1 {
			found = similar[0]
		}
	}
	if found == nil {
		names := make([]string, len(profiles))
		for i, p := range profiles {
			names[i] = p.Name
		}
		return "", "", apperr.New("CONNECTION_NOT_FOUND", "找不到连接：%s。可用连接：%s", key, strings.Join(names, "、"))
	}
	if _, err := s.service.Connect(ctx, found.ID, ""); err != nil {
		if apperr.As(err).Code == "PASSWORD_REQUIRED" {
			return "", "", apperr.New("PASSWORD_REQUIRED", "该连接没有保存密码。请在达梦连接工具里编辑该连接，勾选“记住密码”并保存后重试。")
		}
		return "", "", err
	}
	return found.ID, found.Name, nil
}

func kind(args arguments) (string, error) {
	value := strings.ToUpper(args.text("kind"))
	if value == "" {
		return "TABLE", nil
	}
	if _, err := dm.ParseKind(value); err != nil {
		return "", apperr.New("INVALID_ARGUMENT", "kind 只能是 %s", strings.Join(kinds, "、"))
	}
	return value, nil
}

func (s *server) listSchemas(ctx context.Context, args arguments) (any, error) {
	id, name, err := s.profileID(ctx, args)
	if err != nil {
		return nil, err
	}
	schemas, err := s.handle(ctx, "connection.schemas", map[string]any{"profileId": id})
	if err != nil {
		return nil, err
	}
	return map[string]any{"connection": name, "databaseType": "dm", "schemas": schemas}, nil
}

func (s *server) listObjects(ctx context.Context, args arguments) (any, error) {
	id, _, err := s.profileID(ctx, args)
	if err != nil {
		return nil, err
	}
	schemaName, err := args.required("schema")
	if err != nil {
		return nil, err
	}
	k, err := kind(args)
	if err != nil {
		return nil, err
	}
	value, err := s.handle(ctx, "objects.list", map[string]any{"profileId": id, "schema": schemaName, "kind": k})
	if err != nil {
		return nil, err
	}
	keyword := strings.ToLower(args.text("keyword"))
	objects := []map[string]any{}
	for _, o := range value.([]dm.Object) {
		if keyword != "" && !strings.Contains(strings.ToLower(o.Name), keyword) && !strings.Contains(strings.ToLower(o.Remarks), keyword) {
			continue
		}
		item := map[string]any{"name": o.Name}
		if strings.TrimSpace(o.Remarks) != "" {
			item["remarks"] = o.Remarks
		}
		objects = append(objects, item)
	}
	return map[string]any{"count": len(objects), "objects": objects}, nil
}

func (s *server) describeObject(ctx context.Context, args arguments) (any, error) {
	id, _, err := s.profileID(ctx, args)
	if err != nil {
		return nil, err
	}
	schemaName, err := args.required("schema")
	if err != nil {
		return nil, err
	}
	name, err := args.required("name")
	if err != nil {
		return nil, err
	}
	k, err := kind(args)
	if err != nil {
		return nil, err
	}
	value, err := s.handle(ctx, "object.load", map[string]any{"profileId": id, "schema": schemaName, "name": name, "kind": k})
	if err != nil {
		return nil, err
	}
	result := value.(map[string]any)
	// 数据预览交给 preview_table，避免每次看结构都带回 100 行数据。
	delete(result, "preview")
	delete(result, "previewError")
	for key, v := range result {
		if v == nil || v == "" {
			delete(result, key)
		}
	}
	return result, nil
}

const maxCellChars = 2000

// clipText 截断超过 maxCellChars 的文本，避免撑大返回给 AI 客户端的结果。
func clipText(text string) string {
	if runes := []rune(text); len(runes) > maxCellChars {
		return fmt.Sprintf("%s…（共 %d 字符，已截断）", string(runes[:maxCellChars]), len(runes))
	}
	return text
}

func compactTable(table map[string]any) map[string]any {
	result := map[string]any{}
	var columns []string
	if raw, ok := table["columns"].([]any); ok {
		for _, c := range raw {
			column, _ := c.(map[string]any)
			label, _ := column["label"].(string)
			if label == "" {
				label, _ = column["name"].(string)
			}
			columns = append(columns, label)
		}
	}
	result["columns"] = columns
	rows := [][]any{}
	if raw, ok := table["rows"].([]any); ok {
		for _, r := range raw {
			values, _ := r.([]any)
			for i, v := range values {
				if text, ok := v.(string); ok {
					values[i] = clipText(text)
				}
			}
			rows = append(rows, values)
		}
	}
	result["rows"] = rows
	result["truncated"] = table["truncated"]
	for _, key := range []string{"totalRows", "page", "pageSize"} {
		if v, ok := table[key]; ok {
			result[key] = v
		}
	}
	return result
}

func (s *server) previewTable(ctx context.Context, args arguments) (any, error) {
	id, _, err := s.profileID(ctx, args)
	if err != nil {
		return nil, err
	}
	schemaName, err := args.required("schema")
	if err != nil {
		return nil, err
	}
	name, err := args.required("name")
	if err != nil {
		return nil, err
	}
	pageSize := args.integer("pageSize", 20)
	if pageSize < 1 {
		pageSize = 1
	}
	if pageSize > 100 {
		pageSize = 100
	}
	params := map[string]any{"profileId": id, "schema": schemaName, "name": name, "kind": "TABLE",
		"page": max(1, args.integer("page", 1)), "pageSize": pageSize}
	if filters, ok := args["filters"].([]any); ok {
		params["filters"] = filters
	}
	value, err := s.handle(ctx, "object.preview", params)
	if err != nil {
		return nil, err
	}
	table, err := decodeInto[map[string]any](value)
	if err != nil {
		return nil, err
	}
	return compactTable(table), nil
}

func (s *server) executeSQL(ctx context.Context, args arguments) (any, error) {
	id, _, err := s.profileID(ctx, args)
	if err != nil {
		return nil, err
	}
	sql, err := args.required("sql")
	if err != nil {
		return nil, err
	}
	statements, _ := backend.Statements("SCRIPT", sql, "", 0)
	if err := backend.CheckStatements(statements, s.access == readOnly, s.access == fullAccess); err != nil {
		return nil, err
	}
	q, err := s.service.OpenQuery(ctx, id)
	if err != nil {
		return nil, err
	}
	// 关闭会话时会回滚未提交的事务；只读模式借此兜住带副作用的函数调用等检测不到的写入。
	defer s.service.CloseQuery(q)
	if s.access == readOnly {
		if err := q.SetAutoCommit(ctx, false); err != nil {
			return nil, err
		}
	}
	execution := q.Execute(ctx, statements, backend.ClampResultRows(args.integer("maxRows", 100)))
	results := []map[string]any{}
	for _, outcome := range execution.Outcomes {
		view := map[string]any{"statement": outcome.StatementIndex}
		if outcome.Table != nil {
			table, err := decodeInto[map[string]any](outcome.Table)
			if err != nil {
				return nil, err
			}
			for k, v := range compactTable(table) {
				view[k] = v
			}
		} else {
			view["updateCount"] = outcome.UpdateCount
		}
		results = append(results, view)
	}
	result := map[string]any{"success": execution.Success, "executedStatements": execution.ExecutedStatements,
		"durationMillis": execution.DurationMillis, "results": results}
	if !execution.Success {
		// 说明是第几条、哪一条语句出错；它后面的语句都没有执行。
		result["errorMessage"] = execution.ErrorMessage
		result["totalStatements"] = execution.TotalStatements
		result["failedStatementIndex"] = execution.FailedStatementIndex
		result["failedStatement"] = clipText(execution.FailedStatement)
	}
	if s.access == readOnly {
		result["rolledBack"] = true
	}
	return result, nil
}
