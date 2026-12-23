package record

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"github.com/shouhon/checkstamp/internal/workspace"
)

// パスやOSのメッセージを含む元のエラーは保持しない。
type storageError struct {
	kind      error
	operation string
	cause     string
	number    uint32
}

func (e *storageError) Error() string { return e.kind.Error() }
func (e *storageError) Unwrap() error { return e.kind }

// ReadIssue は一覧と個別照合で共通の記録読取エラーを返す。
func ReadIssue(err error) Issue {
	switch {
	case errors.Is(err, ErrCorrupt):
		return Issue{Code: "record_corrupt", Description: "記録が破損しているか、必須情報が一致しません。"}
	case errors.Is(err, ErrSchema):
		return Issue{Code: "unsupported_schema", Description: "記録の形式の版に対応していません。"}
	default:
		return StorageIssue("record_read_failed", "記録を読み取れませんでした。", err)
	}
}

var (
	errOwnerMismatch    = errors.New("所有情報の不一致")
	errIdentityMismatch = errors.New("保存先の実体の不一致")
)

var operationNames = map[string]string{
	"open_workdir":    "作業ディレクトリの確認",
	"open_storage":    ".checkstamp の確認",
	"read_owner":      "owner の読み取り",
	"verify_owner":    "owner の内容照合",
	"open_runs":       "runs の確認",
	"verify_identity": "保存先の実体照合",
	"list_runs":       "runs の列挙",
	"read_record":     "記録ファイルの読み取り",
	"create_storage":  ".checkstamp の作成",
	"create_owner":    "owner の作成",
	"create_runs":     "runs の作成",
	"create_record":   "開始記録の作成",
	"write_record":    "一時ファイルの保存",
	"replace_record":  "記録ファイルの置換",
}

func failure(kind error, operation string, err error) error {
	var previous *storageError
	if errors.As(err, &previous) {
		return &storageError{kind, previous.operation, previous.cause, previous.number}
	}
	e := &storageError{kind: kind, operation: operation, cause: "io_error"}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		e.number = uint32(errno)
	}
	switch {
	case errors.Is(err, os.ErrPermission):
		e.cause = "access_denied"
	case errors.Is(err, os.ErrNotExist):
		e.cause = "not_found"
	case errno == 32:
		e.cause = "sharing_violation"
	case errors.Is(err, workspace.ErrUnsupported):
		e.cause = "unsupported_type"
	case errors.Is(err, errOwnerMismatch):
		e.cause = "owner_mismatch"
	case errors.Is(err, errIdentityMismatch):
		e.cause = "identity_mismatch"
	}
	return e
}

// StorageIssue は既存の診断コードに、確認できた段階・原因とWindowsのエラー番号だけを添える。
func StorageIssue(code, description string, err error) Issue {
	issue := Issue{Code: code, Description: description}
	var e *storageError
	if code == "working_directory_unavailable" {
		err = failure(ErrRead, "open_workdir", err)
	}
	if !errors.As(err, &e) {
		return issue
	}
	issue.Operation, issue.Cause, issue.OSError = e.operation, e.cause, e.number
	issue.Description += operationNames[e.operation] + "で失敗しました（" + e.operation + "、" + e.cause
	if e.number != 0 {
		issue.Description += fmt.Sprintf("、OSエラー %d", e.number)
	}
	issue.Description += "）。"
	switch e.cause {
	case "access_denied":
		issue.Description += "アクセスが拒否されました。同じ条件での再試行を避け、必要な権限を確認してください。"
	case "not_found":
		issue.Description += "記録を作成した作業ディレクトリと、必要なファイルの有無を確認してください。"
	case "sharing_violation":
		issue.Description += "ほかのプロセスによる使用が終わってから確認してください。"
	case "owner_mismatch", "identity_mismatch", "unsupported_type":
		issue.Description += "保存先の所有情報と種類、移動や差し替えの有無を確認してください。"
	}
	return issue
}
