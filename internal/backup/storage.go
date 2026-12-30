package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// DialHostFunc opens an SSH connection to an inventory host by ID.
type DialHostFunc func(ctx context.Context, hostID int64) (*ssh.Client, string, error)

// Storage abstracts local, SFTP, and S3-compatible backup destinations.
type Storage interface {
	Put(ctx context.Context, key string, file *os.File, size int64) error
	Get(ctx context.Context, key string, dst io.Writer) error
	Delete(ctx context.Context, key string) error
	Test(ctx context.Context) error
}

// OpenStorage constructs the Storage implementation for a stored target.
func OpenStorage(t Target, secret, dataDir string, dial DialHostFunc) (Storage, error) {
	switch t.Kind {
	case TargetLocal:
		var c LocalTargetConfig
		if err := json.Unmarshal(t.Config, &c); err != nil {
			return nil, err
		}
		root := c.Path
		if !filepath.IsAbs(root) {
			root = filepath.Join(dataDir, "backups", root)
		} else if dataDir != "" && filepath.Clean(root) == filepath.Clean(dataDir) {
			return nil, errors.New("local target path must not point to the OpsGate data root (contains secret.key)")
		}
		return &localStorage{root: filepath.Clean(root)}, nil

	case TargetSFTP:
		var c SFTPTargetConfig
		if err := json.Unmarshal(t.Config, &c); err != nil {
			return nil, err
		}
		if dial == nil {
			return nil, errors.New("SFTP dialer not configured")
		}
		return &sftpStorage{hostID: c.HostID, root: path.Clean(c.Path), dial: dial}, nil

	case TargetS3:
		var c S3TargetConfig
		if err := json.Unmarshal(t.Config, &c); err != nil {
			return nil, err
		}
		return &s3Storage{client: &S3Client{
			Endpoint:    c.Endpoint,
			Region:      c.Region,
			Bucket:      c.Bucket,
			Prefix:      c.Prefix,
			AccessKey:   c.AccessKey,
			SecretKey:   secret,
			PathStyle:   c.PathStyle,
			InsecureTLS: c.InsecureTLS,
		}}, nil

	default:
		return nil, fmt.Errorf("unknown target kind %q", t.Kind)
	}
}

func cleanRelativeKey(key string) (string, error) {
	k := strings.TrimLeft(path.Clean("/"+key), "/")
	if k == "" || k == "." || strings.Contains(k, "..") || strings.ContainsRune(k, 0) {
		return "", fmt.Errorf("invalid artifact key %q", key)
	}
	return k, nil
}

// --- Local filesystem storage ---

type localStorage struct{ root string }

func (l *localStorage) resolve(key string) (string, error) {
	k, err := cleanRelativeKey(key)
	if err != nil {
		return "", err
	}
	full := filepath.Join(l.root, filepath.FromSlash(k))
	rel, err := filepath.Rel(l.root, full)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("key escapes root: %q", key)
	}
	// Verify symlinks on the existing root/parent do not escape l.root.
	if realRoot, err := filepath.EvalSymlinks(l.root); err == nil {
		cur := filepath.Dir(full)
		for {
			if realCur, err := filepath.EvalSymlinks(cur); err == nil {
				r, rerr := filepath.Rel(realRoot, realCur)
				if rerr != nil || strings.HasPrefix(r, "..") {
					return "", fmt.Errorf("key escapes root via symlink: %q", key)
				}
				break
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				break
			}
			cur = parent
		}
	}
	return full, nil
}

func (l *localStorage) Test(_ context.Context) error {
	if err := os.MkdirAll(l.root, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(l.root, ".opsgate-probe-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_ = tmp.Close()
	return os.Remove(name)
}

func (l *localStorage) Put(_ context.Context, key string, file *os.File, _ int64) error {
	dst, err := l.resolve(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := io.Copy(tmp, file); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

func (l *localStorage) Get(_ context.Context, key string, dst io.Writer) error {
	src, err := l.resolve(key)
	if err != nil {
		return err
	}
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(dst, f)
	return err
}

func (l *localStorage) Delete(_ context.Context, key string) error {
	dst, err := l.resolve(key)
	if err != nil {
		return err
	}
	err = os.Remove(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// --- SFTP storage (reuses OpsGate SSH inventory host) ---

type sftpStorage struct {
	hostID int64
	root   string
	dial   DialHostFunc
}

func (s *sftpStorage) open(ctx context.Context) (*ssh.Client, *sftp.Client, error) {
	c, _, err := s.dial(ctx, s.hostID)
	if err != nil {
		return nil, nil, err
	}
	sc, err := sftp.NewClient(c)
	if err != nil {
		_ = c.Close()
		return nil, nil, err
	}
	return c, sc, nil
}

func (s *sftpStorage) resolve(key string) (string, error) {
	k, err := cleanRelativeKey(key)
	if err != nil {
		return "", err
	}
	return path.Join(s.root, k), nil
}

func (s *sftpStorage) Test(ctx context.Context) error {
	c, sc, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	defer sc.Close()
	if err := sc.MkdirAll(s.root); err != nil {
		return err
	}
	probe := path.Join(s.root, ".opsgate-probe")
	f, err := sc.OpenFile(probe, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	_ = f.Close()
	return sc.Remove(probe)
}

func (s *sftpStorage) Put(ctx context.Context, key string, file *os.File, _ int64) error {
	dst, err := s.resolve(key)
	if err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	c, sc, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	defer sc.Close()
	if err := sc.MkdirAll(path.Dir(dst)); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	f, err := sc.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, file); err != nil {
		_ = f.Close()
		_ = sc.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = sc.Remove(tmp)
		return err
	}
	if err := sc.PosixRename(tmp, dst); err != nil {
		_ = sc.Remove(tmp)
		return err
	}
	return nil
}

func (s *sftpStorage) Get(ctx context.Context, key string, dst io.Writer) error {
	src, err := s.resolve(key)
	if err != nil {
		return err
	}
	c, sc, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	defer sc.Close()
	f, err := sc.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = io.Copy(dst, f)
	return err
}

func (s *sftpStorage) Delete(ctx context.Context, key string) error {
	dst, err := s.resolve(key)
	if err != nil {
		return err
	}
	c, sc, err := s.open(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	defer sc.Close()
	err = sc.Remove(dst)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// --- S3 storage adapter ---

type s3Storage struct{ client *S3Client }

func (s *s3Storage) Test(ctx context.Context) error { return s.client.Test(ctx) }

func (s *s3Storage) Put(ctx context.Context, key string, file *os.File, size int64) error {
	k, err := cleanRelativeKey(key)
	if err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return s.client.Put(ctx, k, file, size)
}

func (s *s3Storage) Get(ctx context.Context, key string, dst io.Writer) error {
	k, err := cleanRelativeKey(key)
	if err != nil {
		return err
	}
	return s.client.Get(ctx, k, dst)
}

func (s *s3Storage) Delete(ctx context.Context, key string) error {
	k, err := cleanRelativeKey(key)
	if err != nil {
		return err
	}
	return s.client.Delete(ctx, k)
}
