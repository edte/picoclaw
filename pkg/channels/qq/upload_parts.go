package qq

import (
	"context"
	"crypto/md5"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/sipeed/picoclaw/pkg/config"
)

const (
	qqMultipartThreshold = 5 * bytesPerMiB
	qqMaxUploadSize      = config.MaxQQMultipartMediaSize
	qqHeaderDigestSize   = 10_002_432
)

type uploadNumber int64

func (n *uploadNumber) UnmarshalJSON(data []byte) error {
	value, err := strconv.ParseInt(strings.Trim(string(data), `"`), 10, 64)
	*n = uploadNumber(value)
	return err
}

type qqUploadPart struct {
	Index uploadNumber `json:"index"`
	URL   string       `json:"presigned_url"`
	Size  uploadNumber `json:"block_size"`
}

var qqPartsClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (c *QQChannel) uploadMediaParts(ctx context.Context, endpoint string, payload *qqMediaUpload, client *http.Client) ([]byte, error) {
	file, err := os.Open(payload.localPath)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	size := info.Size()
	if !info.Mode().IsRegular() || size <= 0 || size > qqMaxUploadSize {
		return nil, fmt.Errorf("invalid QQ multipart file size %d", size)
	}
	md5sum, sha1sum, header := md5.New(), sha1.New(), md5.New()
	if _, err := io.Copy(io.MultiWriter(md5sum, sha1sum), io.NewSectionReader(file, 0, size)); err != nil {
		return nil, err
	}
	if _, err := io.Copy(header, io.NewSectionReader(file, 0, min(size, qqHeaderDigestSize))); err != nil {
		return nil, err
	}
	base := strings.TrimSuffix(endpoint, "/files")
	body, err := c.api.Transport(ctx, http.MethodPost, base+"/upload_prepare", map[string]any{
		"file_type": payload.FileType, "file_name": payload.FileName, "file_size": size,
		"md5": hex.EncodeToString(md5sum.Sum(nil)), "sha1": hex.EncodeToString(sha1sum.Sum(nil)),
		"md5_10m": hex.EncodeToString(header.Sum(nil)),
	})
	if err != nil {
		return nil, fmt.Errorf("QQ upload_prepare: %w", err)
	}
	var plan struct {
		ID        string         `json:"upload_id"`
		BlockSize uploadNumber   `json:"block_size"`
		Parts     []qqUploadPart `json:"parts"`
	}
	if err := json.Unmarshal(body, &plan); err != nil {
		return nil, fmt.Errorf("invalid QQ multipart upload plan: %w", err)
	}
	block := int64(plan.BlockSize)
	if plan.ID == "" || block <= 0 || block > qqMaxUploadSize || int64(len(plan.Parts)) != (size+block-1)/block {
		return nil, fmt.Errorf("invalid QQ multipart upload plan size")
	}
	seen := make(map[uploadNumber]bool, len(plan.Parts))
	for _, part := range plan.Parts {
		if part.Index < 1 || int64(part.Index) > int64(len(plan.Parts)) || seen[part.Index] {
			return nil, fmt.Errorf("invalid QQ multipart index %d", part.Index)
		}
		seen[part.Index] = true
		offset := (int64(part.Index) - 1) * block
		u, err := url.Parse(part.URL)
		if int64(part.Size) != min(block, size-offset) || err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
			return nil, fmt.Errorf("invalid QQ multipart upload target for part %d", part.Index)
		}
	}
	for _, part := range plan.Parts {
		offset := (int64(part.Index) - 1) * block
		section := io.NewSectionReader(file, offset, int64(part.Size))
		hash := md5.New()
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, part.URL, io.TeeReader(section, hash))
		if err != nil {
			return nil, fmt.Errorf("could not build QQ upload request for part %d", part.Index)
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.ContentLength = int64(part.Size)
		res, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("QQ upload of part %d failed: %w", part.Index, err)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 4096))
		_ = res.Body.Close()
		if res.StatusCode < 200 || res.StatusCode >= 300 {
			return nil, fmt.Errorf("QQ upload of part %d returned HTTP %d", part.Index, res.StatusCode)
		}
		if _, err := c.api.Transport(ctx, http.MethodPost, base+"/upload_part_finish", map[string]any{
			"upload_id": plan.ID, "part_index": part.Index, "block_size": part.Size,
			"md5": hex.EncodeToString(hash.Sum(nil)),
		}); err != nil {
			return nil, fmt.Errorf("QQ upload_part_finish for part %d: %w", part.Index, err)
		}
	}
	return c.api.Transport(ctx, http.MethodPost, endpoint, map[string]any{
		"upload_id": plan.ID, "file_type": payload.FileType, "file_name": payload.FileName, "srv_send_msg": false,
	})
}
