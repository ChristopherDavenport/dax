package box

// This file names, for the box host, what moved out of this package: the box
// host config (internal/boxconfig) and the image, secret, mount and project
// code a place shares with it (internal/boxplace). It goes with the box host.

import (
	"slices"

	"github.com/ChristopherDavenport/dax/internal/boxconfig"
	"github.com/ChristopherDavenport/dax/internal/boxplace"
)

type (
	HostConfig = boxconfig.HostConfig
	Limits     = boxconfig.Limits
	Unit       = boxconfig.Unit
	Files      = boxconfig.Files
	Build      = boxconfig.Build
	Profile    = boxconfig.Profile
	Request    = boxconfig.Request
	Tighten    = boxconfig.Tighten
	Settings   = boxconfig.Settings
	Resolved   = boxconfig.Resolved
	Rules      = boxconfig.Rules

	Runner     = boxplace.Runner
	Call       = boxplace.Call
	CallRunner = boxplace.CallRunner
	CLI        = boxplace.CLI
)

const (
	DefaultProfile       = boxconfig.DefaultProfile
	DefaultUnit          = boxconfig.DefaultUnit
	DefaultImage         = boxconfig.DefaultImage
	DefaultRuntime       = boxconfig.DefaultRuntime
	DefaultMemory        = boxconfig.DefaultMemory
	DefaultCPUs          = boxconfig.DefaultCPUs
	DefaultPids          = boxconfig.DefaultPids
	DefaultUnitMemory    = boxconfig.DefaultUnitMemory
	DefaultUnitCPUs      = boxconfig.DefaultUnitCPUs
	DefaultUnitPids      = boxconfig.DefaultUnitPids
	KindWorkspace        = boxconfig.KindWorkspace
	KindMCP              = boxconfig.KindMCP
	FilesRO              = boxconfig.FilesRO
	FilesRW              = boxconfig.FilesRW
	ExfiltrationAccepted = boxconfig.ExfiltrationAccepted
	StatePath            = boxconfig.StatePath
	MaxDescriptionBytes  = boxconfig.MaxDescriptionBytes
	InternetOff          = boxconfig.InternetOff
	InternetAllow        = boxconfig.InternetAllow
	InternetOn           = boxconfig.InternetOn
)

var (
	HostConfigPath = boxconfig.HostConfigPath
	LoadHostConfig = boxconfig.LoadHostConfig
	ReadHostConfig = boxconfig.ReadHostConfig
	CheckImage     = boxconfig.CheckImage
	CheckName      = boxconfig.CheckName
	CheckMemory    = boxconfig.CheckMemory
	CheckInternet  = boxconfig.CheckInternet
	CheckAllow     = boxconfig.CheckAllow
	CheckTighten   = boxconfig.CheckTighten

	NameFor    = boxplace.NameFor
	ProjectDir = boxplace.ProjectDir
	Self       = boxplace.Self
)

func sortedNames[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}
