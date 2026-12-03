package backend

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"sync"

	"dmconnect/internal/apperr"
	"dmconnect/internal/dm"
)

// session 独占一条数据库连接，供一个 SQL 标签或表格标签使用，事务互不影响。
//
// 手动提交模式下，第一条语句执行时开启事务（sql.Tx），提交或回滚后结束；
// 自动提交模式下语句直接在连接上执行。
type session struct {
	id        string
	profileID string
	db        *sql.DB

	mu         sync.Mutex // 保护下面的字段，执行语句期间一直持有
	conn       *sql.Conn
	tx         *sql.Tx
	autoCommit bool
	pending    bool
	closed     bool

	cancelMu sync.Mutex
	cancel   context.CancelFunc
	// 取消会关闭底层连接；为 true 表示连接已因取消而失效。
	cancelled bool

	closeMessage string
	lostMessage  string
}

func newSession(ctx context.Context, id, profileID string, db *sql.DB, closeMessage, lostMessage string) (*session, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, dm.Friendly(err)
	}
	return &session{id: id, profileID: profileID, db: db, conn: conn, autoCommit: true,
		closeMessage: closeMessage, lostMessage: lostMessage}, nil
}

type sessionStatus struct {
	SessionID          string `json:"sessionId"`
	ProfileID          string `json:"profileId"`
	AutoCommit         bool   `json:"autoCommit"`
	PendingTransaction bool   `json:"pendingTransaction"`
}

func (s *session) status() sessionStatus {
	return sessionStatus{SessionID: s.id, ProfileID: s.profileID, AutoCommit: s.autoCommit, PendingTransaction: s.pending}
}

// ensureConn 在连接因取消或断线失效时换一条新连接；存在未提交事务时不能悄悄换，只能报错。
// 调用方持有 s.mu。
func (s *session) ensureConn(ctx context.Context) error {
	if s.closed {
		return apperr.New("SESSION_NOT_FOUND", "%s", s.closeMessage)
	}
	s.cancelMu.Lock()
	broken := s.cancelled
	s.cancelled = false
	s.cancelMu.Unlock()
	// 取消可能恰好发生在语句结束之后，那时连接仍然可用，不能白白丢掉事务。
	if broken && s.conn != nil && s.conn.PingContext(ctx) != nil {
		s.resetConn()
	}
	if s.conn != nil {
		return nil
	}
	if s.pending {
		s.pending = false
		s.tx = nil
		return apperr.New("TRANSACTION_LOST", "%s", s.lostMessage)
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return dm.Friendly(err)
	}
	s.conn = conn
	return nil
}

func (s *session) resetConn() {
	if s.tx != nil {
		_ = s.tx.Rollback()
		s.tx = nil
	}
	if s.conn != nil {
		_ = s.conn.Close()
		s.conn = nil
	}
}

// executor 返回当前应使用的执行对象：手动提交模式下是事务。调用方持有 s.mu。
func (s *session) executor(ctx context.Context) (dm.Querier, error) {
	if err := s.ensureConn(ctx); err != nil {
		return nil, err
	}
	if s.autoCommit {
		return s.conn, nil
	}
	if s.tx == nil {
		// 事务不绑定单条语句的取消上下文，否则取消一次查询会连带回滚整个事务。
		tx, err := s.conn.BeginTx(context.Background(), nil)
		if err != nil {
			return nil, s.connError(err)
		}
		s.tx = tx
	}
	s.pending = true
	return s.tx, nil
}

// connError 识别连接已失效的错误，下次执行时会自动换连接。调用方持有 s.mu。
func (s *session) connError(err error) error {
	if errors.Is(err, sql.ErrConnDone) || errors.Is(err, sql.ErrTxDone) || errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, context.Canceled) {
		hadTx := s.pending
		s.resetConn()
		if hadTx {
			s.pending = false
			return apperr.New("TRANSACTION_LOST", "%s", s.lostMessage)
		}
	}
	return dm.Friendly(err)
}

// begin 开始一次可取消的执行，返回的 done 必须调用。
func (s *session) begin(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancel(parent)
	s.cancelMu.Lock()
	s.cancel = cancel
	s.cancelMu.Unlock()
	return ctx, func() {
		s.cancelMu.Lock()
		s.cancel = nil
		s.cancelMu.Unlock()
		cancel()
	}
}

// Cancel 取消正在执行的语句。达梦驱动取消时会关闭连接，因此标记连接失效。
func (s *session) Cancel() {
	s.cancelMu.Lock()
	defer s.cancelMu.Unlock()
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
		s.cancelled = true
	}
}

func (s *session) SetAutoCommit(ctx context.Context, autoCommit bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureConn(ctx); err != nil {
		return err
	}
	if autoCommit && s.tx != nil {
		// 和 JDBC 一致：切回自动提交时提交当前事务。
		if err := s.tx.Commit(); err != nil {
			return s.connError(err)
		}
		s.tx = nil
	}
	s.autoCommit = autoCommit
	if autoCommit {
		s.pending = false
	}
	return nil
}

func (s *session) Finish(ctx context.Context, commit bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureConn(ctx); err != nil {
		return err
	}
	if s.tx != nil {
		var err error
		if commit {
			err = s.tx.Commit()
		} else {
			err = s.tx.Rollback()
		}
		s.tx = nil
		if err != nil {
			s.pending = false
			return s.connError(err)
		}
	}
	s.pending = false
	return nil
}

func (s *session) Close() {
	s.Cancel()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	s.resetConn()
	s.pending = false
}
