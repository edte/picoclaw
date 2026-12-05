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
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tencent-connect/botgo/dto"

	"github.com/sipeed/picoclaw/pkg/channels"
)

type transportQQAPI struct {
	fakeQQAPI
	transport func(string, string, any) ([]byte, error)
}

func (a *transportQQAPI) Transport(_ context.Context, method, endpoint string, body any) ([]byte, error) {
	return a.transport(method, endpoint, body)
}

func TestQQMultipartChecksumsAndCompletion(t *testing.T) {
	data := []byte("abcdefghijklmnopqrstuvwxyz")
	path := filepath.Join(t.TempDir(), "example.txt")
	require.NoError(t, os.WriteFile(path, data, 0o600))
	chunks := make(chan string, 2)
	storage := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.Header.Get("Authorization") != "" || r.Header.Get("Content-Type") != "application/octet-stream" {
			t.Errorf("unexpected upload request %s %s", r.Method, r.Header)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		chunks <- string(body)
		w.WriteHeader(http.StatusOK)
	}))
	defer storage.Close()
	endpoint := "https://api.sgroup.qq.com/v2/groups/group/files"
	step := 0
	c := &QQChannel{api: &transportQQAPI{transport: func(method, target string, payload any) ([]byte, error) {
		require.Equal(t, http.MethodPost, method)
		step++
		body := payload.(map[string]any)
		switch step {
		case 1:
			require.Equal(t, strings.TrimSuffix(endpoint, "/files")+"/upload_prepare", target)
			md, sha := md5.Sum(data), sha1.Sum(data)
			require.Equal(t, hex.EncodeToString(md[:]), body["md5"])
			require.Equal(t, hex.EncodeToString(md[:]), body["md5_10m"])
			require.Equal(t, hex.EncodeToString(sha[:]), body["sha1"])
			return []byte(fmt.Sprintf(`{"upload_id":"job","block_size":"15","parts":[{"index":1,"presigned_url":%q,"block_size":15},{"index":"2","presigned_url":%q,"block_size":"11"}]}`, storage.URL+"/1", storage.URL+"/2")), nil
		case 2, 3:
			require.Contains(t, target, "/upload_part_finish")
			want := []string{string(data[:15]), string(data[15:])}[step-2]
			require.Equal(t, want, <-chunks)
			md := md5.Sum([]byte(want))
			require.Equal(t, hex.EncodeToString(md[:]), body["md5"])
			require.Equal(t, uploadNumber(step-1), body["part_index"])
			return []byte(`{}`), nil
		default:
			require.Equal(t, endpoint, target)
			require.Equal(t, "job", body["upload_id"])
			return []byte(`{"file_info":"YQ=="}`), nil
		}
	}}}
	payload := &qqMediaUpload{FileName: "example.txt", FileType: 4, localPath: path}
	response, err := c.uploadMediaParts(t.Context(), endpoint, payload, storage.Client())
	require.NoError(t, err)
	require.Equal(t, 4, step)
	require.JSONEq(t, `{"file_info":"YQ=="}`, string(response))
	c.api = &transportQQAPI{transport: func(_, _ string, _ any) ([]byte, error) {
		return []byte(`{"upload_id":"bad","block_size":26,"parts":[{"index":2,"presigned_url":"https://example.invalid","block_size":26}]}`), nil
	}}
	_, err = c.uploadMediaParts(t.Context(), endpoint, payload, storage.Client())
	require.ErrorContains(t, err, "invalid QQ multipart index")
}

func TestQQModerationAndQuoteHandles(t *testing.T) {
	var calls []string
	ch := &QQChannel{BaseChannel: channels.NewBaseChannel("qq", nil, nil, nil),
		api: &transportQQAPI{transport: func(method, target string, payload any) ([]byte, error) {
			calls = append(calls, method+" "+target)
			if method == http.MethodGet {
				return []byte(`{"members":[{"member_openid":"m"}]}`), nil
			}
			if method == http.MethodPost {
				body, err := json.Marshal(payload)
				require.NoError(t, err)
				if len(calls) == 2 {
					require.Contains(t, string(body), `"op":"update"`)
				} else {
					require.JSONEq(t, `{"members":[{"member_openid":"m","mute_expire_at":"","op":"del"}]}`, string(body))
				}
			}
			return []byte(`{}`), nil
		}}}
	ch.SetRunning(true)
	ch.chatType.Store("g", "group")
	ch.chatType.Store("p", "direct")
	until, err := ch.MuteMember(t.Context(), "g", "m", 60)
	require.NoError(t, err)
	require.NotNil(t, until)
	until, err = ch.MuteMember(t.Context(), "g", "m", 0)
	require.NoError(t, err)
	require.Nil(t, until)
	_, err = ch.MuteMember(t.Context(), "p", "m", 60)
	require.Error(t, err)
	require.NoError(t, ch.DeleteMessage(t.Context(), "p", "msg-id"))
	require.Contains(t, calls[3], "DELETE ")
	require.Contains(t, calls[3], "/v2/users/p/messages/msg-id")
	require.Equal(t, "123", qqReplyHandles(&dto.WSPayload{RawMessage: []byte(`{"d":{"msg_idx":123}}`)})["qq_message_ref"])
}
