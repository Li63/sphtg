//go:build !windows && !darwin

package securestore

func New() (Store, error) {
	return newMemoryStore(), nil
}
