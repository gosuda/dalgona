//go:build !unix

package figure

func sealInheritedDescriptors() error { return nil }
