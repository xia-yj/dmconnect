// Package apperr 定义返回给前端的错误：Code 供界面判断，Message 直接展示给用户。
package apperr

import (
	"errors"
	"fmt"
)

type Error struct {
	Code    string
	Message string
	Data    any
}

func (e *Error) Error() string { return e.Message }

func New(code, format string, args ...any) *Error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...)}
}

func WithData(code, message string, data any) *Error {
	return &Error{Code: code, Message: message, Data: data}
}

// As 取出 *Error；普通错误包装成 BACKEND_ERROR。
func As(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	return &Error{Code: "BACKEND_ERROR", Message: err.Error()}
}
