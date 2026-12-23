// Package filesource resolves plugin file paths from local, S3 or Git
// sources. Plugins that read files (database files, spec documents,
// manifests) embed FileSourceConfig in their config and call
// ResolveFilePath to obtain a local path, downloading from S3 or cloning
// a Git repository into a temporary directory when needed.
//
// It lives in its own package so plugins that don't read files don't
// link the AWS and Git dependencies into their binaries.
package filesource

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	githttp "github.com/go-git/go-git/v5/plumbing/transport/http"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"
	pluginsdk "github.com/marmotdata/plugin-sdk"
	"github.com/rs/zerolog/log"
	"sigs.k8s.io/yaml"
)

// FileSourceConfig configures how a plugin resolves file paths from local, S3 or Git sources.
type FileSourceConfig struct {
	SourceType string           `json:"source_type,omitempty" description:"File source backend (auto-detected from path when empty)" validate:"omitempty,oneof=local s3 git" default:"local" hidden:"true"`
	S3Source   *S3SourceConfig  `json:"s3_source,omitempty" description:"S3 file source configuration" show_when:"source_type:s3"`
	GitSource  *GitSourceConfig `json:"git_source,omitempty" description:"Git repository file source configuration" show_when:"source_type:git"`
}

// S3SourceConfig holds configuration for downloading files from S3.
type S3SourceConfig struct {
	Credentials pluginsdk.AWSCredentials `json:"credentials" description:"AWS credentials for S3 access"`
}

// GitSourceConfig holds configuration for cloning a Git repository.
type GitSourceConfig struct {
	URL        string `json:"url" description:"Git repository URL"`
	Ref        string `json:"ref,omitempty" description:"Branch, tag or commit to check out" default:"main"`
	Path       string `json:"path,omitempty" description:"Subdirectory within the repository"`
	Token      string `json:"token,omitempty" description:"Personal access token for HTTPS auth" sensitive:"true"`
	SSHKeyPath string `json:"ssh_key_path,omitempty" description:"Path to SSH private key for SSH auth"`
}

// Option adjusts how ResolveFilePath fetches a remote source.
type Option func(*resolveOptions)

type resolveOptions struct {
	subdirs []string
}

// WithSubdirs restricts the download to the named subdirectories of the
// resolved path. Plugins that read only part of a directory use it to avoid
// pulling everything: a Delta Lake table holds gigabytes of data files next
// to the small _delta_log the plugin actually reads.
//
// Passing it also means the path is a directory, so an S3 key is treated as
// a prefix even without a trailing slash. Git sources clone the whole
// repository either way, so the option has no effect on them.
func WithSubdirs(dirs ...string) Option {
	return func(o *resolveOptions) {
		o.subdirs = append(o.subdirs, dirs...)
	}
}

// listPrefixes returns the S3 prefixes to list under base. Listing each
// wanted subdirectory separately keeps both the LIST calls and the downloads
// off everything else under base, which for a Delta table is every data file.
func (o *resolveOptions) listPrefixes(base string) []string {
	if len(o.subdirs) == 0 {
		return []string{base}
	}
	var prefixes []string
	for _, dir := range o.subdirs {
		dir = strings.Trim(dir, "/")
		if dir == "" {
			return []string{base}
		}
		prefixes = append(prefixes, base+dir+"/")
	}
	return prefixes
}

// ResolveFilePath resolves a path to a local filesystem path, S3 or git.
//
// What comes from S3 or Git is copied into a temporary directory and the path
// returned stays inside it: a path that leads out is refused, and symbolic
// links that lead out are removed from the copy. A local path is returned as
// it is, so a plugin that reads a local directory decides for itself which
// links in it to follow; os.OpenRoot follows only those that stay inside.
func ResolveFilePath(ctx context.Context, fsc *FileSourceConfig, path string, opts ...Option) (string, func(), error) {
	noop := func() {}

	var ro resolveOptions
	for _, opt := range opts {
		opt(&ro)
	}

	var sourceType string
	if fsc != nil && fsc.SourceType != "" {
		sourceType = fsc.SourceType
	} else {
		sourceType = DetectSourceType(path)
	}

	switch sourceType {
	case "s3":
		return resolveS3Path(ctx, fsc, path, &ro)
	case "git":
		return resolveGitPath(ctx, fsc, path)
	default:
		return path, noop, nil
	}
}

// DetectSourceType infers the file source backend from a path prefix.
func DetectSourceType(path string) string {
	if strings.HasPrefix(path, "s3://") {
		return "s3"
	}
	if strings.HasPrefix(path, "git::") {
		return "git"
	}
	return "local"
}

// ParseS3Path extracts bucket and key from an s3:// URI.
func ParseS3Path(path string) (bucket, key string, err error) {
	if !strings.HasPrefix(path, "s3://") {
		return "", "", fmt.Errorf("not an S3 path: %s", path)
	}
	trimmed := strings.TrimPrefix(path, "s3://")
	parts := strings.SplitN(trimmed, "/", 2)
	if len(parts) == 0 || parts[0] == "" {
		return "", "", fmt.Errorf("invalid S3 path, missing bucket: %s", path)
	}
	bucket = parts[0]
	if len(parts) == 2 {
		key = parts[1]
	}
	return bucket, key, nil
}

// ParseGitPath extracts URL, subpath and ref from a git:: prefixed path.
// Format: git::<url>[//<subpath>][?ref=<ref>]
func ParseGitPath(path string) (url, subPath, ref string) {
	trimmed := strings.TrimPrefix(path, "git::")

	// Extract ref from query parameter
	if idx := strings.Index(trimmed, "?ref="); idx != -1 {
		ref = trimmed[idx+5:]
		trimmed = trimmed[:idx]
	}

	// Extract subpath after // separator, but skip the :// in scheme (e.g. https://)
	// Look for // that isn't preceded by ':'
	searchFrom := 0
	if schemeIdx := strings.Index(trimmed, "://"); schemeIdx != -1 {
		searchFrom = schemeIdx + 3
	}
	if idx := strings.Index(trimmed[searchFrom:], "//"); idx != -1 {
		actualIdx := searchFrom + idx
		subPath = trimmed[actualIdx+2:]
		trimmed = trimmed[:actualIdx]
	}

	url = trimmed
	return url, subPath, ref
}

// ExtractFileSourceConfig extracts a FileSourceConfig from raw plugin config.
func ExtractFileSourceConfig(rawConfig map[string]interface{}) (*FileSourceConfig, error) {
	var fsc FileSourceConfig
	configBytes, err := yaml.Marshal(rawConfig)
	if err != nil {
		return nil, fmt.Errorf("marshaling raw config: %w", err)
	}
	if err := yaml.Unmarshal(configBytes, &fsc); err != nil {
		return nil, fmt.Errorf("unmarshaling into FileSourceConfig: %w", err)
	}
	return &fsc, nil
}

func resolveS3Path(ctx context.Context, fsc *FileSourceConfig, path string, ro *resolveOptions) (string, func(), error) {
	noop := func() {}

	var creds pluginsdk.AWSCredentials

	if fsc != nil && fsc.S3Source != nil {
		creds = fsc.S3Source.Credentials
	}

	if !strings.HasPrefix(path, "s3://") {
		return "", noop, fmt.Errorf("S3 path must start with s3://")
	}

	bucket, key, err := ParseS3Path(path)
	if err != nil {
		return "", noop, err
	}

	awsCfg := &pluginsdk.AWSConfig{Credentials: creds}
	awsConfig, err := awsCfg.NewAWSConfig(ctx)
	if err != nil {
		return "", noop, fmt.Errorf("creating AWS config: %w", err)
	}

	client := s3.NewFromConfig(awsConfig, func(o *s3.Options) {
		if awsConfig.BaseEndpoint != nil {
			o.UsePathStyle = true
			o.BaseEndpoint = awsConfig.BaseEndpoint
		}
	})

	tmpDir, err := os.MkdirTemp("", "marmot-s3-*")
	if err != nil {
		return "", noop, fmt.Errorf("creating temp directory: %w", err)
	}
	cleanup := func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			log.Warn().Err(err).Str("dir", tmpDir).Msg("Failed to clean up temp directory")
		}
	}

	if key != "" && !strings.HasSuffix(key, "/") && len(ro.subdirs) == 0 {
		// Single file download
		localPath, err := inside(tmpDir, filepath.Base(key))
		if err != nil {
			cleanup()
			return "", noop, fmt.Errorf("object s3://%s/%s: %w", bucket, key, err)
		}
		if err := downloadS3Object(ctx, client, bucket, key, localPath); err != nil {
			cleanup()
			return "", noop, fmt.Errorf("downloading s3://%s/%s: %w", bucket, key, err)
		}
		return localPath, cleanup, nil
	}

	// Prefix/directory download
	if err := downloadS3Prefix(ctx, client, bucket, key, tmpDir, ro); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("downloading s3://%s/%s: %w", bucket, key, err)
	}

	return tmpDir, cleanup, nil
}

func downloadS3Object(ctx context.Context, client *s3.Client, bucket, key, localPath string) error {
	dir := filepath.Dir(localPath)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("creating directory %s: %w", dir, err)
	}

	output, err := client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return fmt.Errorf("getting object: %w", err)
	}
	defer output.Body.Close()

	f, err := os.Create(localPath)
	if err != nil {
		return fmt.Errorf("creating file %s: %w", localPath, err)
	}
	defer f.Close()

	if _, err := io.Copy(f, output.Body); err != nil {
		return fmt.Errorf("writing file %s: %w", localPath, err)
	}

	return nil
}

func downloadS3Prefix(ctx context.Context, client *s3.Client, bucket, prefix, tmpDir string, ro *resolveOptions) error {
	base := prefix
	if base != "" && !strings.HasSuffix(base, "/") {
		base += "/"
	}

	for _, listPrefix := range ro.listPrefixes(base) {
		paginator := s3.NewListObjectsV2Paginator(client, &s3.ListObjectsV2Input{
			Bucket: aws.String(bucket),
			Prefix: aws.String(listPrefix),
		})

		for paginator.HasMorePages() {
			page, err := paginator.NextPage(ctx)
			if err != nil {
				return fmt.Errorf("listing objects: %w", err)
			}

			for _, obj := range page.Contents {
				if obj.Key == nil {
					continue
				}
				// Preserve directory structure relative to the base prefix
				relPath := strings.TrimPrefix(*obj.Key, base)
				// Skip the empty key and directory markers, which are not files
				if relPath == "" || strings.HasSuffix(relPath, "/") {
					continue
				}

				localPath, err := inside(tmpDir, relPath)
				if err != nil {
					return fmt.Errorf("object s3://%s/%s: %w", bucket, *obj.Key, err)
				}
				if err := downloadS3Object(ctx, client, bucket, *obj.Key, localPath); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func resolveGitPath(ctx context.Context, fsc *FileSourceConfig, path string) (string, func(), error) {
	noop := func() {}

	var repoURL, subPath, ref string
	var token, sshKeyPath string

	if fsc != nil && fsc.GitSource != nil {
		repoURL = fsc.GitSource.URL
		subPath = fsc.GitSource.Path
		ref = fsc.GitSource.Ref
		token = fsc.GitSource.Token
		sshKeyPath = fsc.GitSource.SSHKeyPath
	}

	if strings.HasPrefix(path, "git::") {
		parsedURL, parsedSubPath, parsedRef := ParseGitPath(path)
		if repoURL == "" {
			repoURL = parsedURL
		}
		if subPath == "" {
			subPath = parsedSubPath
		}
		if ref == "" {
			ref = parsedRef
		}
	}

	if repoURL == "" {
		return "", noop, fmt.Errorf("Git repository URL not specified")
	}

	if ref == "" {
		ref = "main"
	}

	if _, err := inside("", subPath); err != nil {
		return "", noop, fmt.Errorf("path in the repository: %w", err)
	}

	tmpDir, err := os.MkdirTemp("", "marmot-git-*")
	if err != nil {
		return "", noop, fmt.Errorf("creating temp directory: %w", err)
	}
	cleanup := func() {
		if err := os.RemoveAll(tmpDir); err != nil {
			log.Warn().Err(err).Str("dir", tmpDir).Msg("Failed to clean up temp directory")
		}
	}

	cloneOpts := &git.CloneOptions{
		URL:   repoURL,
		Depth: 1,
	}

	if token != "" {
		cloneOpts.Auth = &githttp.BasicAuth{
			Username: "x-access-token",
			Password: token,
		}
	} else if sshKeyPath != "" {
		keys, err := gitssh.NewPublicKeysFromFile("git", sshKeyPath, "")
		if err != nil {
			cleanup()
			return "", noop, fmt.Errorf("loading SSH key from %s: %w", sshKeyPath, err)
		}
		cloneOpts.Auth = keys
	}

	cloneOpts.ReferenceName = plumbing.NewBranchReferenceName(ref)
	_, err = git.PlainCloneContext(ctx, tmpDir, false, cloneOpts)
	if err != nil {
		if err2 := os.RemoveAll(tmpDir); err2 != nil {
			log.Warn().Err(err2).Msg("Failed to clean up failed clone dir")
		}
		if err3 := os.MkdirAll(tmpDir, 0o750); err3 != nil {
			cleanup()
			return "", noop, fmt.Errorf("re-creating temp dir: %w", err3)
		}

		cloneOpts.ReferenceName = plumbing.NewTagReferenceName(ref)
		_, err = git.PlainCloneContext(ctx, tmpDir, false, cloneOpts)
		if err != nil {
			cleanup()
			return "", noop, fmt.Errorf("cloning repository %s (ref %s): %w", repoURL, ref, err)
		}
	}

	// Plugins read the files, not the history, and its config holds the
	// repository URL with any password in it.
	if err := os.RemoveAll(filepath.Join(tmpDir, git.GitDirName)); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("removing the history of %s: %w", repoURL, err)
	}
	if err := removeLinksOut(tmpDir); err != nil {
		cleanup()
		return "", noop, fmt.Errorf("checking the links in %s: %w", repoURL, err)
	}

	localPath, err := inside(tmpDir, subPath)
	if err != nil {
		cleanup()
		return "", noop, fmt.Errorf("path in the repository: %w", err)
	}
	return localPath, cleanup, nil
}

// inside joins dir and a slash-separated path within it, and refuses a path
// that leads out.
func inside(dir, path string) (string, error) {
	path = strings.TrimLeft(path, "/")
	if path == "" {
		return dir, nil
	}
	if !filepath.IsLocal(path) {
		return "", fmt.Errorf("%q leads out of the directory it is in", path)
	}
	return filepath.Join(dir, path), nil
}

// removeLinksOut removes the symbolic links under dir that lead out of it or
// nowhere, so whatever reads the copy cannot follow them.
func removeLinksOut(dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		// Following the link through root fails when any step of it leaves.
		if _, err := root.Stat(path); err == nil {
			return nil
		}
		log.Warn().Str("link", path).Msg("Ignored a symbolic link that leads out of the repository or nowhere")
		return root.Remove(path)
	})
}
