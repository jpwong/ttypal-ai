// Package version holds the build version injected at link time.
package version

// Version is overridden with:
//
//	go build -ldflags "-X gitlab.gz.cvte.cn/lubo/system/ttypal/internal/version.Version=1.2.3"
var Version = "0.1.0-dev"
