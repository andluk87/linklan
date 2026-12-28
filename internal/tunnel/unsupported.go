//go:build !windows

package tunnel

import (
	"errors"
	"fmt"
	"syscall"

	"linklan/internal/model"
)

func datagramError(err error) bool {
	code, _ := errors.AsType[syscall.Errno](err)
	switch code {
	case syscall.EMSGSIZE, syscall.ECONNRESET, syscall.ENETRESET,
		syscall.ECONNREFUSED, syscall.EHOSTUNREACH, syscall.ENETUNREACH:
		return true
	}
	return false
}

func NewAdapter(n model.Network) (Adapter, error) {
	return nil, fmt.Errorf("Клиент поддерживает Windows 10/11 x64")
}
func LoadStore() (*Store, error) { return nil, fmt.Errorf("DPAPI доступен на Windows") }
