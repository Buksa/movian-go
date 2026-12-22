//go:build linux && !android

package main

import (
	"os"
	"testing"
)

func TestAllowMdevGDBOnlyForExactOne(t *testing.T) {
	original := setPtracer
	defer func() { setPtracer = original }()

	for _, value := range []string{"unset", "0", "true", "1 "} {
		t.Run(value, func(t *testing.T) {
			old, existed := os.LookupEnv("MOVIAN_MDEV_ALLOW_GDB")
			t.Cleanup(func() {
				if existed {
					_ = os.Setenv("MOVIAN_MDEV_ALLOW_GDB", old)
				} else {
					_ = os.Unsetenv("MOVIAN_MDEV_ALLOW_GDB")
				}
			})
			if value == "unset" {
				_ = os.Unsetenv("MOVIAN_MDEV_ALLOW_GDB")
			} else {
				t.Setenv("MOVIAN_MDEV_ALLOW_GDB", value)
			}
			calls := 0
			setPtracer = func() error {
				calls++
				return nil
			}

			allowMdevGDB()
			if calls != 0 {
				t.Fatalf("setPtracer called %d times for value %q", calls, value)
			}
		})
	}

	t.Run("1", func(t *testing.T) {
		t.Setenv("MOVIAN_MDEV_ALLOW_GDB", "1")
		calls := 0
		setPtracer = func() error {
			calls++
			return nil
		}

		allowMdevGDB()
		if calls != 1 {
			t.Fatalf("setPtracer called %d times, want 1", calls)
		}
	})
}
