package integrationtools

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestWebReadHTMLAndPagination(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/article", http.StatusFound)
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, `<!doctype html><html><head><title>测试页面</title></head>
<body><nav>Navigation text</nav><div>Related articles</div><main>
<h1>正文🙂</h1><p>这是内容。<a href="/reference">参考资料</a></p>
</main></body></html>`)
	}))
	defer server.Close()
	tool := newTestWebReadTool(t, server.URL)

	address := server.URL + "/start"
	first := executeWebRead(t, tool, map[string]any{"url": address, "max": 7})
	require.Equal(t, "测试页面", first.Title)
	require.Equal(t, server.URL+"/article", first.URL)
	require.Equal(t, 0, first.Start)
	require.Equal(t, 7, first.End)
	require.Equal(t, first.End, utf8.RuneCountInString(first.Text))
	require.True(t, utf8.ValidString(first.Text))

	// As Max does, read subsequent pages from the saved copy even if the
	// remote resource has gone away.
	server.Close()
	rest := executeWebRead(t, tool, map[string]any{"url": address, "offset": float64(first.End)})
	require.Equal(t, int32(1), requests.Load())
	require.Equal(t, first.End, rest.Start)
	require.Equal(t, first.Length, rest.End)
	require.Equal(t, first.File, rest.File)
	text := first.Text + rest.Text
	require.Contains(t, text, "# 正文🙂")
	require.Contains(t, text, "[参考资料]("+server.URL+"/reference)")
	require.NotContains(t, text, "Navigation text")
	require.NotContains(t, text, "Related articles")
	saved, err := os.ReadFile(first.File)
	require.NoError(t, err)
	require.True(t, strings.HasSuffix(string(saved), "\n\n"+text))

	after := executeWebRead(t, tool, map[string]any{"url": address, "offset": float64(1000000)})
	require.Equal(t, rest.Length, after.Start)
	require.Equal(t, after.Start, after.End)
	require.Empty(t, after.Text)
}

func TestWebReadPDF(t *testing.T) {
	if _, err := exec.LookPath("pdftotext"); err != nil {
		t.Skip("pdftotext is required for the PDF integration test")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = io.WriteString(w, webReadTestPDF())
	}))
	defer server.Close()

	result := executeWebRead(t, newTestWebReadTool(t, server.URL), map[string]any{"url": server.URL})
	require.Equal(t, "Alice webread PDF", result.Text)
	require.Equal(t, len(result.Text), result.Length)
}

func TestWebReadResultLimit(t *testing.T) {
	text := strings.Repeat("文字🙂", 1600)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, text)
	}))
	defer server.Close()
	tool := newTestWebReadTool(t, server.URL)

	result := tool.Execute(context.Background(), map[string]any{"url": server.URL, "max": webReadMaxChars})
	require.False(t, result.IsError, result.ForLLM)
	require.LessOrEqual(t, len(result.ForLLM), webReadResultLimit)
	var page webReadResult
	require.NoError(t, json.Unmarshal([]byte(result.ForLLM), &page))
	require.Greater(t, page.End, 0)
	require.Less(t, page.End, page.Length)
	require.Equal(t, string([]rune(text)[:page.End]), page.Text)
}

func TestWebReadErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write([]byte{137, 80, 78, 71})
	}))
	defer server.Close()
	tool := newTestWebReadTool(t, server.URL)
	for _, tt := range []struct {
		name string
		args map[string]any
		want string
	}{
		{"HTTP failure", map[string]any{"url": server.URL + "/missing"}, "HTTP 404"},
		{"unsupported type", map[string]any{"url": server.URL}, "unsupported content type image/png"},
		{"negative offset", map[string]any{"url": server.URL, "offset": -1}, "offset must be a non-negative integer"},
		{"fractional max", map[string]any{"url": server.URL, "max": 1.5}, "max must be a non-negative integer"},
		{"private host", map[string]any{"url": "http://127.0.0.2"}, "private or local network"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			result := tool.Execute(context.Background(), tt.args)
			require.True(t, result.IsError)
			require.Contains(t, result.ForLLM, tt.want)
		})
	}
}

func newTestWebReadTool(t *testing.T, address string) *WebReadTool {
	t.Helper()
	host, _ := serverHostAndPort(t, address)
	fetcher, err := NewWebFetchToolWithConfig(50000, "", "", testFetchLimit, []string{host})
	require.NoError(t, err)
	return &WebReadTool{fetcher: fetcher, cacheDir: t.TempDir()}
}

func executeWebRead(t *testing.T, tool *WebReadTool, args map[string]any) webReadResult {
	t.Helper()
	result := tool.Execute(context.Background(), args)
	require.False(t, result.IsError, result.ForLLM)
	var page webReadResult
	require.NoError(t, json.Unmarshal([]byte(result.ForLLM), &page))
	return page
}

func webReadTestPDF() string {
	stream := "BT /F1 14 Tf 10 60 Td (Alice webread PDF) Tj ET\n"
	objects := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 100] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", len(stream), stream),
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	offsets := make([]int, 0, len(objects))
	for i, object := range objects {
		offsets = append(offsets, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&b, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return b.String()
}
