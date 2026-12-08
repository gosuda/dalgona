//go:build gui && windows

package main

import (
	"context"
	"os"

	"golang.org/x/sys/windows/registry"
)

func resolveLoginPath(_ context.Context, current string) string {
	machine := readWindowsRegistryPath(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`)
	user := readWindowsRegistryPath(registry.CURRENT_USER, `Environment`)
	return mergePathList(string(os.PathListSeparator), true, current, user, machine)
}

func readWindowsRegistryPath(root registry.Key, subKey string) string {
	k, err := registry.OpenKey(root, subKey, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer func() { _ = k.Close() }()
	raw, _, err := k.GetStringValue("Path")
	if err != nil {
		return ""
	}
	expanded, err := registry.ExpandString(raw)
	if err != nil {
		return raw
	}
	return expanded
}
