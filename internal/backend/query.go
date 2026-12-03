package backend

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"sync"
	"time"
	"unicode"

	"dmconnect/internal/apperr"
	"dmconnect/internal/dm"
	"dmconnect/internal/sqlscript"
)

const (
	defaultResultRows = 100
	maxResultRows     = 5000
)

// ClampResultRows 把结果行数上限归到 100 / 1000 / 5000 三档。
func ClampResultRows(requested int) int {
	switch {
	case requested <= defaultResultRows:
		return defaultResultRows
	case requested <= 1000:
		return 1000
	default:
		return maxResultRows
	}
}

type querySession struct {
	*session
	resultsMu sync.Mutex
	results   map[string]*dm.ResultTable
}

type statementOutcome struct {
	StatementIndex int             `json:"statementIndex"`
	ResultIndex    int             `json:"resultIndex"`
	ResultID       *string         `json:"resultId"`
	Table          *dm.ResultTable `json:"table"`
	UpdateCount    *int64          `json:"updateCount"`
}

// ExecutionResult 和前端 ExecutionResult 类型一致。
type ExecutionResult struct {
	Outcomes             []statementOutcome `json:"outcomes"`
	Success              bool               `json:"success"`
	ErrorMessage         string             `json:"errorMessage"`
	SQLState             string             `json:"sqlState"`
	VendorCode           int                `json:"vendorCode"`
	DurationMillis       int64              `json:"durationMillis"`
	ExecutedStatements   int                `json:"executedStatements"`
	TotalStatements      int                `json:"totalStatements"`
	FailedStatementIndex int                `json:"failedStatementIndex"`
	FailedStatement      string             `json:"failedStatement"`
	HistoryWarning       string             `json:"historyWarning"`
	AutoCommit           bool               `json:"autoCommit"`
	PendingTransaction   bool               `json:"pendingTransaction"`
}

type sessionParams struct {
	SessionID         string `json:"sessionId"`
	AutoCommit        *bool  `json:"autoCommit"`
	TransactionAction string `json:"transactionAction"`
}

func (s *Service) openQuery(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[profileIDParams](raw)
	if err != nil {
		return nil, err
	}
	q, err := s.OpenQuery(ctx, params.ProfileID)
	if err != nil {
		return nil, err
	}
	return q.status(), nil
}

// OpenQuery 为一个 SQL 标签创建独立会话。
func (s *Service) OpenQuery(ctx context.Context, profileID string) (*querySession, error) {
	ws, err := s.workspace(profileID)
	if err != nil {
		return nil, err
	}
	session, err := newSession(ctx, newID(), profileID, ws.db, "SQL 会话已经关闭",
		"数据库连接已失效，未提交的事务已被数据库回滚；请重新执行需要的语句")
	if err != nil {
		return nil, err
	}
	q := &querySession{session: session, results: map[string]*dm.ResultTable{}}
	s.mu.Lock()
	s.queries[q.id] = q
	s.mu.Unlock()
	return q, nil
}

func (s *Service) query(id string) (*querySession, error) {
	if err := required(id, "sessionId"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.queries[id]
	if q == nil {
		return nil, apperr.New("SESSION_NOT_FOUND", "SQL 会话已经关闭")
	}
	return q, nil
}

func (s *Service) queryStatus(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	q, err := s.query(params.SessionID)
	if err != nil {
		return nil, err
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.status(), nil
}

type executeParams struct {
	SessionID      string `json:"sessionId"`
	SQL            string `json:"sql"`
	Mode           string `json:"mode"`
	Selection      string `json:"selection"`
	CaretOffset    int    `json:"caretOffset"`
	MaxRows        int    `json:"maxRows"`
	AllowDangerous bool   `json:"allowDangerous"`
	ReadOnly       bool   `json:"readOnly"`
}

// Statements 按执行模式取出要执行的语句。
func Statements(mode, sql, selection string, caret int) ([]string, error) {
	switch mode {
	case "", "SCRIPT":
		return sqlscript.Split(sql), nil
	case "SELECTION":
		return sqlscript.Split(selection), nil
	case "CURRENT_STATEMENT":
		if statement, ok := sqlscript.CurrentStatement(sql, caret); ok {
			return []string{statement.SQL}, nil
		}
		return nil, nil
	}
	return nil, apperr.New("INVALID_ARGUMENT", "未知的 SQL 执行模式：%s", mode)
}

// CheckStatements 拦截空 SQL、只读模式下的写语句，以及未确认的危险语句。
func CheckStatements(statements []string, readOnly, allowDangerous bool) error {
	if len(statements) == 0 {
		return apperr.New("NO_SQL", "没有可执行的 SQL")
	}
	if readOnly {
		if writable := sqlscript.FindWritable(statements); len(writable) > 0 {
			return apperr.WithData("READ_ONLY_SQL", "只读模式只允许执行查询语句", writable)
		}
	}
	if dangerous := sqlscript.FindDangerous(statements); len(dangerous) > 0 && !allowDangerous {
		return apperr.WithData("DANGEROUS_SQL", "检测到可能造成数据丢失或权限变更的 SQL", dangerous)
	}
	return nil
}

func (s *Service) executeQuery(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[executeParams](raw)
	if err != nil {
		return nil, err
	}
	q, err := s.query(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := required(params.SQL, "sql"); err != nil && params.Mode != "SELECTION" {
		return nil, err
	}
	statements, err := Statements(params.Mode, params.SQL, params.Selection, params.CaretOffset)
	if err != nil {
		return nil, err
	}
	if err := CheckStatements(statements, params.ReadOnly, params.AllowDangerous); err != nil {
		return nil, err
	}
	result := q.Execute(ctx, statements, ClampResultRows(params.MaxRows))
	if s.recordHistory {
		if profile, ok, _ := s.store.Profile(q.profileID); ok {
			if err := s.store.AddHistory(profile.ID, profile.Name, result.Success, time.Duration(result.DurationMillis)*time.Millisecond,
				strings.Join(statements, ";\n\n")); err != nil {
				result.HistoryWarning = err.Error()
			}
		}
	}
	return result, nil
}

// Execute 依次执行语句，遇到错误即停止；结果集保存在会话里供导出。
func (q *querySession) Execute(parent context.Context, statements []string, maxRows int) *ExecutionResult {
	started := time.Now()
	result := &ExecutionResult{Outcomes: []statementOutcome{}, TotalStatements: len(statements)}
	q.mu.Lock()
	defer q.mu.Unlock()
	results := map[string]*dm.ResultTable{}
	ctx, done := q.begin(parent)
	defer done()
	for index, statement := range statements {
		result.ExecutedStatements++
		outcomes, err := q.executeOne(ctx, statement, index+1, maxRows, results)
		result.Outcomes = append(result.Outcomes, outcomes...)
		if err != nil {
			if ctx.Err() != nil {
				err = q.connError(err)
				if apperr.As(err).Code != "TRANSACTION_LOST" {
					err = apperr.New("CANCELLED", "查询已取消")
				}
			}
			result.ErrorMessage = err.Error()
			result.VendorCode = dm.VendorCode(err)
			result.FailedStatementIndex = index + 1
			result.FailedStatement = statement
			break
		}
	}
	result.Success = result.FailedStatementIndex == 0
	result.DurationMillis = time.Since(started).Milliseconds()
	result.AutoCommit = q.autoCommit
	result.PendingTransaction = q.pending
	q.resultsMu.Lock()
	q.results = results
	q.resultsMu.Unlock()
	return result
}

func (q *querySession) executeOne(ctx context.Context, statement string, statementIndex, maxRows int, results map[string]*dm.ResultTable) ([]statementOutcome, error) {
	executor, err := q.executor(ctx)
	if err != nil {
		return nil, err
	}
	if !returnsRows(statement) {
		res, err := executor.ExecContext(ctx, statement)
		if err != nil {
			return nil, q.connError(err)
		}
		count, _ := res.RowsAffected()
		return []statementOutcome{{StatementIndex: statementIndex, ResultIndex: 1, UpdateCount: &count}}, nil
	}
	rows, err := executor.QueryContext(ctx, statement)
	if err != nil {
		return nil, q.connError(err)
	}
	defer rows.Close()
	var outcomes []statementOutcome
	for resultIndex := 1; ; resultIndex++ {
		columns, err := rows.Columns()
		if err != nil {
			return outcomes, q.connError(err)
		}
		if len(columns) == 0 {
			zero := int64(0)
			outcomes = append(outcomes, statementOutcome{StatementIndex: statementIndex, ResultIndex: resultIndex, UpdateCount: &zero})
		} else {
			table, err := dm.ReadTable(rows, maxRows)
			if err != nil {
				return outcomes, q.connError(err)
			}
			id := newID()
			results[id] = table
			outcomes = append(outcomes, statementOutcome{StatementIndex: statementIndex, ResultIndex: resultIndex, ResultID: &id, Table: table})
		}
		if !rows.NextResultSet() {
			break
		}
	}
	if err := rows.Err(); err != nil && err != sql.ErrNoRows {
		return outcomes, q.connError(err)
	}
	return outcomes, nil
}

// returnsRows 判断语句是否可能返回结果集：查询、过程调用和匿名块走 Query，其余走 Exec 以拿到影响行数。
func returnsRows(statement string) bool {
	text := strings.TrimLeftFunc(sqlscript.StripLeadingComments(statement), func(r rune) bool { return unicode.IsSpace(r) || r == '(' })
	end := strings.IndexFunc(text, func(r rune) bool { return !(unicode.IsLetter(r) || r == '_') })
	if end < 0 {
		end = len(text)
	}
	switch strings.ToUpper(text[:end]) {
	case "SELECT", "WITH", "VALUES", "SHOW", "DESC", "DESCRIBE", "EXPLAIN", "CALL", "EXEC", "EXECUTE", "BEGIN", "DECLARE":
		return true
	}
	return false
}

func (s *Service) cancelQuery(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	q, err := s.query(params.SessionID)
	if err != nil {
		return nil, err
	}
	q.Cancel()
	return map[string]any{"cancelled": true}, nil
}

func (s *Service) queryAutoCommit(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	q, err := s.query(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := q.SetAutoCommit(ctx, params.AutoCommit == nil || *params.AutoCommit); err != nil {
		return nil, err
	}
	return q.status(), nil
}

func (s *Service) queryFinish(ctx context.Context, raw json.RawMessage, commit bool) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	q, err := s.query(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := q.Finish(ctx, commit); err != nil {
		return nil, err
	}
	return q.status(), nil
}

func (s *Service) closeQuery(ctx context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[sessionParams](raw)
	if err != nil {
		return nil, err
	}
	q, err := s.query(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := finishPending(ctx, q.session, params.TransactionAction, "此 SQL 标签存在未提交事务"); err != nil {
		return nil, err
	}
	s.mu.Lock()
	delete(s.queries, q.id)
	s.mu.Unlock()
	q.Close()
	return map[string]any{"closed": true}, nil
}

// CloseQuery 关闭会话并回滚未提交事务，供 MCP 使用。
func (s *Service) CloseQuery(q *querySession) {
	s.mu.Lock()
	delete(s.queries, q.id)
	s.mu.Unlock()
	q.Close()
}

func finishPending(ctx context.Context, session *session, action, message string) error {
	session.mu.Lock()
	pending := session.pending
	session.mu.Unlock()
	if !pending {
		return nil
	}
	switch strings.ToUpper(action) {
	case "COMMIT":
		return session.Finish(ctx, true)
	case "ROLLBACK":
		return session.Finish(ctx, false)
	}
	return apperr.New("PENDING_TRANSACTION", "%s", message)
}

func (s *Service) exportResultCSV(_ context.Context, raw json.RawMessage) (any, error) {
	params, err := decode[struct {
		SessionID string `json:"sessionId"`
		ResultID  string `json:"resultId"`
		Path      string `json:"path"`
	}](raw)
	if err != nil {
		return nil, err
	}
	q, err := s.query(params.SessionID)
	if err != nil {
		return nil, err
	}
	if err := required(params.Path, "path"); err != nil {
		return nil, err
	}
	q.resultsMu.Lock()
	table := q.results[params.ResultID]
	q.resultsMu.Unlock()
	if table == nil {
		return nil, apperr.New("RESULT_NOT_FOUND", "结果集已过期，请重新执行查询")
	}
	if err := dm.WriteResultCSV(table, params.Path); err != nil {
		return nil, err
	}
	return map[string]any{"path": params.Path}, nil
}
