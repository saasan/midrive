package misskey

import (
	"errors"
	"fmt"
)

type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	if e.Code == "" {
		return fmt.Sprintf("misskey: HTTP %d", e.Status)
	}
	return fmt.Sprintf("misskey: HTTP %d %s: %s", e.Status, e.Code, e.Message)
}

func IsCode(err error, code string) bool {
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Code == code
}
