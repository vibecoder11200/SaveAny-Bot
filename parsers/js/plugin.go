//go:build !no_jsparser

package js

import "github.com/blang/semver"

var (
	LatestParserVersion  = semver.MustParse("1.0.0")
	MinimumParserVersion = semver.MustParse("1.0.0")
	SupportedAPIVersion  = "1"
)

type PluginMeta struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	APIVersion  string `json:"apiVersion,omitempty"`
	Description string `json:"description"`
	Author      string `json:"author"`
	// AllowHosts lists the hosts this plugin may reach when they resolve to a
	// non-public address, such as a private media server. Every other
	// non-public destination is refused by the ghttp egress policy.
	AllowHosts []string `json:"allowHosts,omitempty"`
}

type ParserMethod uint

const (
	_ ParserMethod = iota
	ParserMethodCanHandle
	ParserMethodParse
)
