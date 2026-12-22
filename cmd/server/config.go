package main

import (
	"fmt"
	"os"
)

// requireEnv returns the value of the named environment variable, or an
// error naming it when it is unset or empty.
func requireEnv(name string) (string, error) {
	v := os.Getenv(name)
	if v == "" {
		return "", fmt.Errorf("required environment variable %s is not set", name)
	}
	return v, nil
}
