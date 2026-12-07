package sncb

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
)

// CliError is a result the CLI prints as {"error": {code, message, ...details}} with exit code Exit.
type CliError struct {
	Code    string
	Message string
	Exit    int
	Details Obj
	Text    string // printed instead of the JSON when set (claim --format text)
}

func (e *CliError) Error() string { return e.Message }

func cliError(code, message string, details ...KV) *CliError {
	return &CliError{Code: code, Message: message, Exit: 1, Details: details}
}

func (e *CliError) output() Obj {
	return Obj{{"error", append(Obj{{"code", e.Code}, {"message", e.Message}}, e.Details...)}}
}

func asCliError(err error, code string) (*CliError, bool) {
	var c *CliError
	if errors.As(err, &c) && (code == "" || c.Code == code) {
		return c, true
	}
	return nil, false
}

// fsMessage words a file-system error the way Node.js does ("ENOENT: no such file or directory,
// open 'x'"), so messages match the original CLI for the common cases.
func fsMessage(err error, syscallName, path string) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Sprintf("ENOENT: no such file or directory, %s '%s'", syscallName, path)
	case errors.Is(err, fs.ErrPermission):
		return fmt.Sprintf("EACCES: permission denied, %s '%s'", syscallName, path)
	case errors.Is(err, syscall.EISDIR):
		return "EISDIR: illegal operation on a directory, read"
	case errors.Is(err, syscall.ENOTDIR):
		return fmt.Sprintf("ENOTDIR: not a directory, %s '%s'", syscallName, path)
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Err.Error()
	}
	return err.Error()
}
