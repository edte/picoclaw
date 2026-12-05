package integrationtools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"

	"github.com/sipeed/picoclaw/pkg/logger"
	"github.com/sipeed/picoclaw/pkg/utils"
)

const (
	webReadDefaultChars = 3000
	webReadMaxChars     = 12000
	webReadResultLimit  = 10 * 1024
	webReadTextLimit    = 4 * 1024 * 1024
	webReadCacheSize    = 8
	webReadCacheAge     = 2 * time.Hour
	webReadTimeout      = 30 * time.Second
)

type WebReadTool struct {
	fetcher  *WebFetchTool
	cacheDir string
}

func NewWebReadTool(fetcher *WebFetchTool, workspace string) *WebReadTool {
	key := sha256.Sum256([]byte(workspace))
	return &WebReadTool{
		fetcher:  fetcher,
		cacheDir: filepath.Join(os.TempDir(), fmt.Sprintf("picoclaw-webread-%x", key[:8])),
	}
}

func (t *WebReadTool) Name() string { return "webread" }

func (t *WebReadTool) Description() string {
	return "Read the main text of a web page as Markdown, or extract text from a PDF. " +
		"Returns text, start, end, length, and a temporary file with the full text. " +
		"Use end as the next offset to continue from the cached copy."
}

func (t *WebReadTool) Parameters() map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"url": map[string]any{
				"type": "string", "description": "HTTP or HTTPS address to read",
			},
			"offset": map[string]any{
				"type": "integer", "minimum": 0, "default": 0,
				"description": "Character to start from. Use the previous result's end to continue.",
			},
			"max": map[string]any{
				"type": "integer", "minimum": 0, "maximum": webReadMaxChars, "default": webReadDefaultChars,
				"description": "Maximum characters to return. The tool result size may shorten the page.",
			},
		},
		"required": []string{"url"},
	}
}

type webReadPage struct {
	URL   string `json:"url"`
	Title string `json:"title"`
}

type webReadResult struct {
	webReadPage
	Text   string `json:"text"`
	Start  int    `json:"start"`
	End    int    `json:"end"`
	Length int    `json:"length"`
	File   string `json:"file"`
}

func (t *WebReadTool) Execute(ctx context.Context, args map[string]any) *ToolResult {
	address, ok := args["url"].(string)
	if !ok || strings.TrimSpace(address) == "" {
		return ErrorResult("url is required")
	}
	address = strings.TrimSpace(address)
	if err := t.fetcher.validateURL(address); err != nil {
		return ErrorResult(err.Error())
	}
	offset, err := webReadIntArg(args, "offset", 0)
	if err != nil {
		return ErrorResult(err.Error())
	}
	maxChars, err := webReadIntArg(args, "max", webReadDefaultChars)
	if err != nil {
		return ErrorResult(err.Error())
	}

	key := sha256.Sum256([]byte(address))
	path := filepath.Join(t.cacheDir, fmt.Sprintf("%x.md", key))
	var page webReadPage
	var text string
	var cached bool
	if offset > 0 {
		page, text, cached = loadWebReadPage(path)
		cached = cached && t.fetcher.validateURL(page.URL) == nil
	}
	if !cached {
		ctx, cancel := context.WithTimeout(ctx, webReadTimeout)
		defer cancel()
		page, text, err = t.read(ctx, address)
		if err != nil {
			return ErrorResult(err.Error())
		}
		if err = t.save(path, page, text); err != nil {
			logger.DebugCF("tool", "Could not cache webread result", map[string]any{"url": address, "error": err.Error()})
			path = ""
		}
	}

	length := utf8.RuneCountInString(text)
	start := min(offset, length)
	end := start + min(maxChars, webReadMaxChars, length-start)
	tail := text[webReadByteOffset(text, start):]
	result := webReadResult{webReadPage: page, Start: start, Length: length, File: path}
	for {
		result.Text, result.End = tail[:webReadByteOffset(tail, end-start)], end
		data, err := json.Marshal(result)
		if err != nil {
			return ErrorResult(err.Error())
		}
		if len(data) <= webReadResultLimit {
			logger.DebugCF("tool", "Webread page ready", map[string]any{
				"url": page.URL, "start": start, "end": end, "length": length, "cached": cached,
			})
			return NewToolResult(string(data))
		}
		if end == start {
			return ErrorResult("webread result metadata is too large")
		}
		end = start + (end-start)/2
	}
}

func webReadByteOffset(text string, characters int) int {
	for i := range text {
		if characters == 0 {
			return i
		}
		characters--
	}
	return len(text)
}

func webReadIntArg(args map[string]any, name string, fallback int) (int, error) {
	value, ok := args[name]
	if !ok {
		return fallback, nil
	}
	number := fmt.Sprint(value)
	if f, ok := value.(float64); ok {
		number = strconv.FormatFloat(f, 'f', -1, 64)
	}
	n, err := strconv.Atoi(number)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer", name)
	}
	return n, nil
}

func (t *WebReadTool) read(ctx context.Context, address string) (webReadPage, string, error) {
	resp, body, err := t.fetcher.fetch(ctx, address)
	if err != nil {
		return webReadPage{}, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return webReadPage{}, "", fmt.Errorf("HTTP %s", resp.Status)
	}
	page := webReadPage{URL: address}
	if resp.Request != nil && resp.Request.URL != nil {
		page.URL = resp.Request.URL.String()
	}

	contentType := resp.Header.Get("Content-Type")
	kind, params, _ := mime.ParseMediaType(contentType)
	if kind == "" {
		kind, _, _ = mime.ParseMediaType(http.DetectContentType(body))
	}
	var text string
	switch {
	case kind == "application/pdf" || bytes.HasPrefix(body, []byte("%PDF-")):
		text, err = readPDFText(ctx, body)
	case kind == "text/html" || kind == "application/xhtml+xml":
		page.Title, text, err = readWebHTML(body, contentType, page.URL)
	case strings.HasPrefix(kind, "text/"), kind == "application/json", kind == "application/xml",
		kind == "application/javascript", strings.HasSuffix(kind, "+json"), strings.HasSuffix(kind, "+xml"):
		text = strings.ToValidUTF8(string(body), "\uFFFD")
		if label := params["charset"]; label != "" {
			if decoded, decodeErr := charset.NewReaderLabel(label, bytes.NewReader(body)); decodeErr == nil {
				var data []byte
				data, err = io.ReadAll(io.LimitReader(decoded, webReadTextLimit+1))
				text = string(data)
			}
		}
	default:
		return webReadPage{}, "", fmt.Errorf("unsupported content type %s; expected HTML, PDF, or text", kind)
	}
	if err != nil {
		return webReadPage{}, "", err
	}
	if len(text) > webReadTextLimit {
		return webReadPage{}, "", fmt.Errorf("extracted text exceeds %d bytes", webReadTextLimit)
	}
	if strings.TrimSpace(text) == "" {
		return webReadPage{}, "", errors.New("page has no readable text; it may require a browser")
	}
	return page, text, nil
}

func readWebHTML(body []byte, contentType, address string) (string, string, error) {
	decoded, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return "", "", fmt.Errorf("decode HTML: %w", err)
	}
	doc, err := html.Parse(decoded)
	if err != nil {
		return "", "", fmt.Errorf("parse HTML: %w", err)
	}
	base, _ := url.Parse(address)
	var main, article *html.Node
	var title string
	articles := 0
	for node := range doc.Descendants() {
		if node.Type != html.ElementNode {
			continue
		}
		switch node.Data {
		case "title":
			if title == "" && node.FirstChild != nil {
				title = strings.Join(strings.Fields(node.FirstChild.Data), " ")
				title = title[:webReadByteOffset(title, 200)]
			}
		case "main":
			if main == nil {
				main = node
			}
		case "article":
			article = node
			articles++
		case "a":
			if base != nil {
				for i, attr := range node.Attr {
					if attr.Key == "href" && strings.TrimSpace(attr.Val) != "" {
						if link, err := url.Parse(strings.TrimSpace(attr.Val)); err == nil {
							node.Attr[i].Val = base.ResolveReference(link).String()
						}
						break
					}
				}
			}
		case "img":
			node.Attr = nil
		}
	}
	if main == nil && articles == 1 {
		main = article
	}
	if main != nil {
		if text := utils.HTMLNodeToMarkdown(main); text != "" {
			return title, text, nil
		}
	}
	return title, utils.HTMLNodeToMarkdown(doc), nil
}

func readPDFText(ctx context.Context, body []byte) (string, error) {
	binary, err := exec.LookPath("pdftotext")
	if err != nil {
		// Entware installs tools here, outside the gateway service's PATH.
		binary, err = exec.LookPath("/opt/bin/pdftotext")
		if err != nil {
			return "", errors.New("PDF text extraction requires pdftotext")
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-layout", "-enc", "UTF-8", "-", "-")
	cmd.Stdin = bytes.NewReader(body)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", fmt.Errorf("read PDF output: %w", err)
	}
	if err = cmd.Start(); err != nil {
		return "", fmt.Errorf("start pdftotext: %w", err)
	}
	data, readErr := io.ReadAll(io.LimitReader(out, webReadTextLimit+1))
	if readErr != nil || len(data) > webReadTextLimit {
		cancel()
	}
	waitErr := cmd.Wait()
	if readErr != nil {
		return "", fmt.Errorf("read PDF output: %w", readErr)
	}
	if len(data) > webReadTextLimit {
		return "", fmt.Errorf("extracted text exceeds %d bytes", webReadTextLimit)
	}
	if ctx.Err() != nil {
		return "", fmt.Errorf("read PDF: %w", ctx.Err())
	}
	if waitErr != nil {
		return "", fmt.Errorf("read PDF: %w", waitErr)
	}
	text := strings.TrimSpace(string(data))
	if text == "" {
		return "", errors.New("PDF has no selectable text")
	}
	return text, nil
}

func loadWebReadPage(path string) (webReadPage, string, bool) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || time.Since(info.ModTime()) >= webReadCacheAge {
		return webReadPage{}, "", false
	}
	if info.Size() > webReadTextLimit+webReadResultLimit {
		return webReadPage{}, "", false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return webReadPage{}, "", false
	}
	header, text, ok := bytes.Cut(data, []byte("\n\n"))
	var page webReadPage
	if !ok || json.Unmarshal(header, &page) != nil {
		return webReadPage{}, "", false
	}
	return page, string(text), true
}

func (t *WebReadTool) save(path string, page webReadPage, text string) error {
	if err := os.MkdirAll(t.cacheDir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(t.cacheDir, ".page-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()

	if err = json.NewEncoder(file).Encode(page); err != nil {
		return err
	}
	if _, err = io.WriteString(file, "\n"+text); err != nil {
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), path); err != nil {
		return err
	}

	entries, _ := os.ReadDir(t.cacheDir)
	recent := make([]os.FileInfo, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".md") && !strings.HasPrefix(name, ".page-") {
			continue
		}
		if info, err := entry.Info(); err == nil && info.Mode().IsRegular() {
			if time.Since(info.ModTime()) >= webReadCacheAge {
				_ = os.Remove(filepath.Join(t.cacheDir, name))
			} else if strings.HasSuffix(name, ".md") {
				recent = append(recent, info)
			}
		}
	}
	sort.Slice(recent, func(i, j int) bool { return recent[i].ModTime().After(recent[j].ModTime()) })
	for _, entry := range recent[min(len(recent), webReadCacheSize):] {
		_ = os.Remove(filepath.Join(t.cacheDir, entry.Name()))
	}
	return nil
}
