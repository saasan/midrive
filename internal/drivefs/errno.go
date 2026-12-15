package drivefs

import (
	"errors"
	"log"
	"net/http"
	"syscall"

	"midrive/internal/misskey"
)

func toErrno(err error) syscall.Errno {
	var apiErr *misskey.APIError
	if !errors.As(err, &apiErr) {
		return syscall.EIO
	}
	switch apiErr.Code {
	case "NO_SUCH_FILE", "NO_SUCH_FOLDER", "NO_SUCH_PARENT_FOLDER":
		return syscall.ENOENT
	case "HAS_CHILD_FILES_OR_FOLDERS":
		return syscall.ENOTEMPTY
	case "NO_FREE_SPACE":
		return syscall.ENOSPC
	case "MAX_FILE_SIZE_EXCEEDED":
		return syscall.EFBIG
	case "RECURSIVE_NESTING", "INVALID_FILE_NAME":
		return syscall.EINVAL
	}
	if apiErr.Status == http.StatusUnauthorized || apiErr.Status == http.StatusForbidden || apiErr.Code == "ACCESS_DENIED" {
		log.Printf("midrive: access denied by Misskey: %v", err)
		return syscall.EACCES
	}
	return syscall.EIO
}
