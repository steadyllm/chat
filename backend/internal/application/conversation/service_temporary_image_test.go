package conversation

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/channel"
	appcm "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/contentmoderation"
	appupload "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/upload"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	infrallm "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/llm"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/ports/llm"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/shared/security"
)

type temporaryImageRoutes struct {
	textTaskRouteResolverStub
	url   string
	tasks []string
}

func (r *temporaryImageRoutes) ResolveRoute(_ context.Context, in channel.ResolveRouteInput) (*channel.ResolvedRoute, error) {
	protocol := llm.AdapterOpenAIImageGenerations
	if in.TaskType == channel.TaskTypeImageEdit {
		protocol = llm.AdapterOpenAIImageEdits
	}
	if in.UserID != 1 || in.ConversationID != 0 || in.Scope != channel.RouteScopeUser || !channel.IsRouteAllowedForTask(in.TaskType, `["image_gen","image_edit"]`, protocol) {
		return nil, channel.ErrAllRoutesUnavailable
	}
	r.tasks = append(r.tasks, in.TaskType)
	return &channel.ResolvedRoute{PlatformModelName: in.PlatformModelName, UpstreamModel: "gpt-image-2", BaseURL: r.url, Protocol: protocol, ModelCapabilitiesJSON: "{}"}, nil
}

func temporaryImageRequest(task string) TemporaryChatInput {
	return TemporaryChatInput{UserID: 1, SessionID: "temporary-session", ClientRunID: "temporary-run", Model: "gpt-image-2", TaskType: task, Messages: []TemporaryChatMessage{{Role: "user", Content: "draw"}}}
}

// Real JSON and multipart adapters. No conversation repository, object store or replay registry.
func TestTemporaryImageGenerationAndRepeatedEdit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, image.NewNRGBA(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/images/generations":
			var payload map[string]any
			if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || payload["stream"] == true || payload["prompt"] != "draw" || payload["previous_response_id"] != nil {
				t.Error("wrong generation payload")
			}
		case "/v1/images/edits":
			if err := r.ParseMultipartForm(1 << 20); err != nil {
				t.Error(err)
				return
			}
			defer r.MultipartForm.RemoveAll()
			if r.FormValue("stream") == "true" || r.FormValue("prompt") != "draw" || len(r.MultipartForm.File) != 1 {
				t.Error("wrong edit payload")
			}
			for _, files := range r.MultipartForm.File {
				if len(files) != 1 {
					t.Error("unselected image sent")
					return
				}
				raw, err := files[0].Open()
				if err != nil {
					t.Error(err)
					return
				}
				defer raw.Close()
				if _, err := png.Decode(raw); err != nil {
					t.Error(err)
				}
			}
		default:
			t.Error("wrong upstream endpoint")
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(encoded.Bytes()), "url": "https://example.test/private", "revised_prompt": "private"}}, "usage": map[string]any{"input_tokens": 11, "output_tokens": 7}})
	}))
	defer server.Close()
	client := infrallm.NewClient(security.OutboundPolicy{})
	defer client.CloseIdleConnections()
	routes := &temporaryImageRoutes{url: server.URL}
	cfg := config.NewRuntime(config.Config{MaxUploadFileBytes: 1024 * 1024, FileAllowedMIMETypes: "image/png", MaxMessageFiles: 3})
	s := &Service{cfg: cfg, routeResolver: routes, llmClient: client, uploadSvc: appupload.NewServiceWithRuntime(cfg, nil, nil, appupload.Hooks{}, appupload.ErrorSet{}, "")}
	var source []byte
	for i, task := range []string{"image_generation", "image_edit", "image_edit"} {
		input := temporaryImageRequest(task)
		input.ClientRunID += string(rune('a' + i))
		if i > 0 {
			input.Attachments = []TemporaryChatAttachment{{Reader: bytes.NewReader(source), FileName: "input.png", MimeType: "image/png", DeclaredSize: int64(len(source))}}
		}
		released := false
		input.ReleaseAttachmentSources = func() { released = true }
		var data []byte
		input.OnEvent = func(kind string, p map[string]any) error {
			if kind != "temporary_image_chunk" || p["mime_type"] != "image/png" || p["last"] != true || len(p) != 4 || !released {
				t.Fatalf("invalid result event %q", kind)
			}
			var err error
			data, err = base64.StdEncoding.DecodeString(p["b64_json"].(string))
			return err
		}
		result, err := s.StreamTemporaryChat(t.Context(), input, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(routes.tasks) != i+1 || routes.tasks[i] != task || !bytes.Equal(encoded.Bytes(), data) {
			t.Fatalf("wrong route or output for turn %d", i)
		}
		if !result.Billable || result.LLMCallCount != 1 || result.AssistantMessage.ContentType != "image" || result.UserMessage.InputTokens != 11 || result.AssistantMessage.OutputTokens != 7 {
			t.Fatal("missing image or billing information")
		}
		if result.AssistantMessage.Content != "" || result.AssistantMessage.Attachments != "" || result.AssistantMessage.ConversationID != 0 || result.UserMessage.ID != 0 || result.AssistantMessage.ID != 0 {
			t.Fatal("persistent content leaked into the result")
		}
		if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
			t.Fatal("staged file leaked")
		}
		source = data
	}
}

func TestTemporaryImageRejectsInvalidTurns(t *testing.T) {
	for _, test := range []struct {
		task         string
		files, turns int
	}{
		{"video_generation", 0, 1}, {"image_edit", 0, 1}, {"image_generation", 1, 1}, {"image_edit", 17, 1}, {"image_edit", 1, 3}, {"image_generation", 0, 3},
	} {
		input := temporaryImageRequest(test.task)
		for range test.files {
			input.Attachments = append(input.Attachments, TemporaryChatAttachment{Reader: strings.NewReader("invalid")})
		}
		if test.turns == 3 {
			input.Messages = append(input.Messages, TemporaryChatMessage{Role: "assistant", Content: "prior"}, TemporaryChatMessage{Role: "user", Content: "next"})
		}
		if err := ValidateTemporaryChatInput(input); err == nil {
			t.Errorf("accepted invalid request %+v", test)
		}
	}
	for _, task := range []string{"", "chat", "image_generation"} {
		if err := ValidateTemporaryChatInput(temporaryImageRequest(task)); err != nil {
			t.Error(err)
		}
	}
}

func TestTemporaryImageEventsBoundedAndCancellable(t *testing.T) {
	images := []appcm.OutputImageSource{{Data: bytes.Repeat([]byte{27}, 400000), MimeType: "image/png"}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	err := emitTemporaryImages(ctx, func(_ string, p map[string]any) error {
		calls++
		if p["last"] != false || len(p["b64_json"].(string)) > 256*1024 {
			t.Fatal("unbounded chunk")
		}
		cancel()
		return nil
	}, images)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatal("continued after cancellation")
	}
}

type temporaryImageStreamStub struct {
	temporaryLLMGatewayStub
}

func (s *temporaryImageStreamStub) GenerateStream(_ context.Context, _ llm.RouteConfig, in llm.GenerateInput, emit func(llm.GenerateStreamEvent) error) (*llm.GenerateOutput, error) {
	s.inputs = append(s.inputs, in)
	if err := emit(llm.GenerateStreamEvent{GeneratedImagePartial: true, GeneratedImage: &llm.GeneratedImage{B64JSON: "private"}}); err != nil {
		return nil, err
	}
	return s.output, nil
}

func TestTemporaryImageDoesNotExposePreviewsOrInvalidOutputs(t *testing.T) {
	gateway := &temporaryImageStreamStub{}
	gateway.output = &llm.GenerateOutput{GeneratedImages: []llm.GeneratedImage{{B64JSON: base64.StdEncoding.EncodeToString([]byte("not an image"))}}}
	route := &channel.ResolvedRoute{PlatformModelName: "gpt-image-2", UpstreamModel: "gpt-image-2", Protocol: llm.AdapterOpenAIImageGenerations, ModelCapabilitiesJSON: `{"image":{"stream":true}}`}
	s := &Service{cfg: config.NewRuntime(config.Config{}), llmClient: gateway, routeResolver: &textTaskRouteResolverStub{routes: map[string]*channel.ResolvedRoute{"gpt-image-2": route}}}
	input := temporaryImageRequest(channel.TaskTypeImageGeneration)
	input.Options = map[string]any{"store": true, "previous_response_id": "prior"}
	input.OnEvent = func(kind string, _ map[string]any) error { t.Fatalf("unexpected event: %s", kind); return nil }
	result, err := s.StreamTemporaryChat(t.Context(), input, nil)
	if !errors.Is(err, ErrGeneratedMediaArtifactUnavailable) || result == nil || !result.Billable {
		t.Fatalf("invalid result handling: %v", err)
	}
	if len(gateway.inputs) != 1 || !gateway.inputs[0].Ephemeral || gateway.inputs[0].ConversationID != 0 || gateway.inputs[0].Options["store"] != nil || gateway.inputs[0].Options["previous_response_id"] != nil {
		t.Fatal("temporary request state leaked")
	}
}

func TestTemporaryImageRejectsNonImageAndReleasesInput(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TMPDIR", dir)
	cfg := config.NewRuntime(config.Config{MaxUploadFileBytes: 1024, FileAllowedMIMETypes: "text/plain,image/png"})
	s := &Service{cfg: cfg, llmClient: &temporaryLLMGatewayStub{}, routeResolver: &temporaryImageRoutes{}, uploadSvc: appupload.NewServiceWithRuntime(cfg, nil, nil, appupload.Hooks{}, appupload.ErrorSet{}, "")}
	input := temporaryImageRequest(channel.TaskTypeImageEdit)
	input.Attachments = []TemporaryChatAttachment{{Reader: strings.NewReader("unrelated"), FileName: "input.txt", MimeType: "text/plain", DeclaredSize: 9}}
	released := false
	input.ReleaseAttachmentSources = func() { released = true }
	if result, err := s.StreamTemporaryChat(t.Context(), input, nil); err == nil || result != nil || !released {
		t.Fatal("expected rejection before billing and released sources")
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal("rejected input left temporary files")
	}
}

func TestTemporaryImageStreamPolicy(t *testing.T) {
	for _, protocol := range []string{llm.AdapterOpenAIImageGenerations, llm.AdapterOpenAIImageEdits} {
		for _, name := range []string{"gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"} {
			for _, tc := range []struct {
				caps              string
				ephemeral, normal bool
			}{
				{"", false, true}, {"{}", false, true}, {`{"image":{"stream":false}}`, false, false}, {`{"image":{"stream":true}}`, true, true},
			} {
				if mediaImageStreamEnabled(protocol, name, tc.caps, true) != tc.ephemeral || mediaImageStreamEnabled(protocol, name, tc.caps, false) != tc.normal {
					t.Errorf("wrong stream selection for %s / %s / %s", protocol, name, tc.caps)
				}
			}
		}
	}
	if !mediaImageStreamEnabled(llm.AdapterOpenRouterImages, "example", "{}", true) {
		t.Error("unexpected change to another adapter")
	}
}
