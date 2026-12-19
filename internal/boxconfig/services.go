package boxconfig

// The box host config's services: containers beside a box's place, from a compose
// file the person wrote, on an internal network with no route out (workspace-mcp's
// box, the set workspace-mcp/service). The type mirrors the library's
// command.ServicesConfig, since this package holds the standard library alone;
// internal/boxplace converts it and the library validates it again.

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// MaxServicesReadySeconds bounds services.ready_seconds, as the maker does.
const MaxServicesReadySeconds = 300

// Services is the config's services member.
type Services struct {
	// File is the compose file. A relative path is relative to the session's
	// project directory and read from its committed HEAD in clone mode; in rw mode
	// the box refuses a file inside the directory, so give an absolute path outside.
	// With no file, the images alone are given: the compose file the project's root
	// workspace.md names is used (project_file on, a clone place).
	File string `json:"file,omitempty"`
	// Images are the images a service may run (exact, or repo:* for any tag). The
	// maker never pulls: an image must be on the host already. None allows no image.
	Images []string `json:"images,omitempty"`
	// ReadySeconds is how long make waits for the services; 0 is the maker's default.
	ReadySeconds int `json:"ready_seconds,omitempty"`
	// VolumeBytes is the size cap of a service's memory-backed volumes; 0 is the maker's.
	VolumeBytes int64 `json:"volume_bytes,omitempty"`
	// Max is the most services in one place; 0 is the default.
	Max int `json:"max,omitempty"`
}

func (s *Services) clone() *Services {
	if s == nil {
		return nil
	}
	c := *s
	c.Images = slices.Clone(s.Images)
	return &c
}

// check refuses a services member that cannot work; field names its scope
// ("services" or "profiles.x.services").
func (s *Services) check(field string) error {
	if s == nil {
		return nil
	}
	if s.File == "" && len(s.Images) == 0 {
		return fmt.Errorf("%s: give file (a compose file) or images (the images a project's workspace.md may name)", field)
	}
	if strings.ContainsRune(s.File, 0) || len(s.File) > MaxArgBytes {
		return fmt.Errorf("%s.file: not a path", field)
	}
	if len(s.Images) > MaxPatterns {
		return fmt.Errorf("%s.images: %d images; at most %d", field, len(s.Images), MaxPatterns)
	}
	for _, im := range s.Images {
		if im == "" || len(im) > MaxArgBytes || strings.ContainsAny(im, " \t\n\x00") {
			return fmt.Errorf("%s.images: %q is not an image", field, im)
		}
	}
	if s.ReadySeconds < 0 || s.ReadySeconds > MaxServicesReadySeconds {
		return fmt.Errorf("%s.ready_seconds %d: between 0 (the default) and %d", field, s.ReadySeconds, MaxServicesReadySeconds)
	}
	if s.VolumeBytes < 0 {
		return fmt.Errorf("%s.volume_bytes %d: not negative", field, s.VolumeBytes)
	}
	if s.Max < 0 || s.Max > 64 {
		return fmt.Errorf("%s.max %d: between 0 (the default) and 64", field, s.Max)
	}
	return nil
}

// checkServices refuses the host's and each profile's services member that cannot
// work, and a check that names services when its scope has no services member.
func (h HostConfig) checkServices() error {
	if err := h.Services.check("services"); err != nil {
		return err
	}
	for _, name := range sortedNames(h.Profiles) {
		p := h.Profiles[name]
		field := "profiles." + name
		if err := p.Services.check(field + ".services"); err != nil {
			return err
		}
		svc := h.Services
		if p.Services != nil {
			svc = p.Services
		}
		if err := checkServiceNames(name, h.mergeChecks(p), svc); err != nil {
			return err
		}
	}
	if len(h.Profiles) == 0 {
		return checkServiceNames("", h.Checks, h.Services)
	}
	return nil
}

// checkServiceNames refuses a check that names services when the resolved config has
// none, naming the check; a name's shape is the library's to check.
func checkServiceNames(profile string, cs map[string]Check, svc *Services) error {
	if svc != nil {
		return nil
	}
	for _, n := range sortedNames(cs) {
		if len(cs[n].Services) > 0 {
			where := ""
			if profile != "" {
				where = " (profile " + profile + ")"
			}
			return errors.New("check " + n + where + ": names services but the box host config has no services member; add one or remove the check's services")
		}
	}
	return nil
}

// The values of project_file.
const (
	ProjectFileOn  = "on"
	ProjectFileOff = "off"
)

// checkProjectFile refuses a project_file value that is not on, off or empty; prefix is
// "" for the host and "profiles.x." for a profile.
func checkProjectFile(prefix, v string) error {
	switch v {
	case "", ProjectFileOn, ProjectFileOff:
		return nil
	}
	return fmt.Errorf(`%sproject_file %q: want "on" (the default) or "off"`, prefix, v)
}
