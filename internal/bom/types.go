package bom

import "github.com/ovoVHV/arduino-cloud-build-engine/internal/boards"

const (
	SchemaVersion = 3
	// Bump when preprocessing, dependency resolution, code generation, linking
	// or packaging changes the meaning of a build with otherwise identical inputs.
	BuildSemanticVersion = 3
	LibraryAuditPolicy   = "all_matching_library_files_excluding_declared_dirs_v3"
)

// DefaultLibraryExcludedDirs are the ONLY library subdirectories excluded from BoM hashing
// and are explicitly self-declared inside every generated Manifest for full auditability.
var DefaultLibraryExcludedDirs = []string{".*", "examples", "src_cpp_backup"}

// FileEntry records an individual audited file participating in a build identity.
type FileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	Role   string `json:"role"`
}

// ToolEntry records an audited executable toolchain component.
type ToolEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Version string `json:"version"`
}

// LibraryEntry records every source, header, archive, and metadata file of an installed library.
type LibraryEntry struct {
	Name    string      `json:"name"`
	Scope   string      `json:"scope"` // "core" or "user"
	Version string      `json:"version,omitempty"`
	Root    string      `json:"root"`
	Files   []FileEntry `json:"files"`
}

// EnvironmentManifest is the complete, auditable, fail-closed BoM v3 representation
// of a worker's build environment for a specific board target.
type EnvironmentManifest struct {
	SchemaVersion       int             `json:"schema_version"`
	BaseFQBN            string          `json:"base_fqbn"`
	ArchPool            boards.ArchPool `json:"arch_pool"`
	CoreVersion         string          `json:"core_version"`
	ArduinoCLIVersion   string          `json:"arduino_cli_version"`
	LibraryAuditPolicy  string          `json:"library_audit_policy"`
	LibraryExcludedDirs []string        `json:"library_excluded_dirs"`
	ArduinoCLI          ToolEntry       `json:"arduino_cli"`
	Compiler            ToolEntry       `json:"compiler"`
	Linker              ToolEntry       `json:"linker"`
	Esptool             *ToolEntry      `json:"esptool,omitempty"`
	Objcopy             *ToolEntry      `json:"objcopy,omitempty"`
	PlatformConfigs     []FileEntry     `json:"platform_configs"`
	CoreSources         []FileEntry     `json:"core_sources"`
	Variants            []FileEntry     `json:"variants"`
	SDKFlags            []FileEntry     `json:"sdk_flags"`
	LinkerScripts       []FileEntry     `json:"linker_scripts"`
	SDKArchives         []FileEntry     `json:"sdk_archives"`
	ToolScripts         []FileEntry     `json:"tool_scripts"`
	Libraries           []LibraryEntry  `json:"libraries"`
	PrecompiledCores    []FileEntry     `json:"precompiled_cores"`
	PrecompiledHeaders  []FileEntry     `json:"precompiled_headers"`
	Bootloaders         []FileEntry     `json:"bootloaders"`
	FastPathAssets      []FileEntry     `json:"fast_path_assets,omitempty"`
	EnvironmentDigest   string          `json:"environment_digest"`
}

// BuildManifest is the immutable per-build BoM v3 audit record combining the full
// EnvironmentManifest with normalized sketch sources and board options.
type BuildManifest struct {
	BuildSemanticVersion int               `json:"build_semantic_version,omitempty"`
	LinkPolicy           string            `json:"link_policy,omitempty"`
	SchemaVersion        int               `json:"schema_version"`
	FQBN                 string            `json:"fqbn"`
	BaseFQBN             string            `json:"base_fqbn"`
	BoardOptions         map[string]string `json:"board_options,omitempty"`
	ArchPool             boards.ArchPool   `json:"arch_pool"`
	CoreVersion          string            `json:"core_version"`
	ArduinoCLIVersion    string            `json:"arduino_cli_version"`
	LibraryAuditPolicy   string            `json:"library_audit_policy"`
	LibraryExcludedDirs  []string          `json:"library_excluded_dirs"`
	EnvironmentDigest    string            `json:"environment_digest"`
	SourceDigest         string            `json:"source_digest"`
	Sources              []FileEntry       `json:"sources"`
	PlatformConfigs      []FileEntry       `json:"platform_configs"`
	CoreSources          []FileEntry       `json:"core_sources"`
	Variants             []FileEntry       `json:"variants"`
	SDKFlags             []FileEntry       `json:"sdk_flags"`
	LinkerScripts        []FileEntry       `json:"linker_scripts"`
	SDKArchives          []FileEntry       `json:"sdk_archives"`
	ToolScripts          []FileEntry       `json:"tool_scripts"`
	Libraries            []LibraryEntry    `json:"libraries"`
	PrecompiledCores     []FileEntry       `json:"precompiled_cores"`
	PrecompiledHeaders   []FileEntry       `json:"precompiled_headers"`
	Bootloaders          []FileEntry       `json:"bootloaders"`
	FastPathAssets       []FileEntry       `json:"fast_path_assets,omitempty"`
	ArduinoCLI           ToolEntry         `json:"arduino_cli"`
	Compiler             ToolEntry         `json:"compiler"`
	Linker               ToolEntry         `json:"linker"`
	Esptool              *ToolEntry        `json:"esptool,omitempty"`
	Objcopy              *ToolEntry        `json:"objcopy,omitempty"`
	BuildHash            string            `json:"build_hash"`
}
