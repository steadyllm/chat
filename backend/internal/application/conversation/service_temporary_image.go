package conversation

import (
	"context"
	"encoding/base64"
	"os"
	"strings"
	"time"

	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/channel"
	appcm "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/contentmoderation"
	appupload "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/upload"
	model "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/conversation"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/ports/llm"
	"github.com/google/uuid"
)

// 临时图片只有一个用户回合。沿用图片协议、计费与审核，不创建会话、运行、文件或重放事件。
func (s *Service) streamTemporaryImage(ctx context.Context, input TemporaryChatInput) (*SendMessageResult, error) {
	started := time.Now()
	route, err := s.routeResolver.ResolveRoute(ctx, channel.ResolveRouteInput{
		PlatformModelName: strings.TrimSpace(input.Model), TaskType: input.TaskType, Scope: channel.RouteScopeUser,
		UserID: input.UserID, RequestID: input.RequestID,
	})
	if err != nil {
		return nil, mapRouteResolutionError(err)
	}
	endpoint := llm.EndpointImageGenerations
	edit := input.TaskType == channel.TaskTypeImageEdit
	if edit {
		endpoint = llm.EndpointImageEdits
	}
	if (edit && !llm.IsImageEditAdapter(route.Protocol)) || (!edit && !llm.IsImageGenerationAdapter(route.Protocol)) {
		return nil, ErrMediaRouteProtocolMismatch
	}
	cfg := s.cfg.Snapshot()
	ref, title := s.llmAttribution()
	rc := routeConfigFromResolved(route, endpoint, ref, title)
	options := stripTemporaryChatProviderStateOptions(filterModelOptions(input.Options, route.Protocol, modelOptionPolicyConfig{
		Mode: cfg.ModelOptionPolicyMode, AllowedPathsJSON: cfg.ModelOptionAllowedPaths, DeniedPathsJSON: cfg.ModelOptionDeniedPaths,
		ModelCapabilitiesJSON: route.ModelCapabilitiesJSON, Controls: input.Controls,
	}))
	if llm.NormalizeAdapter(route.Protocol) == llm.AdapterGeminiInteractions {
		options = withGeminiInteractionResponseType(options, "image")
		rc.Endpoint = llm.EndpointInteractions
	}
	if err = s.ensureUsageBudgetCoversEstimate(ctx, input.UsageAuthorization, route, options, usageBudgetEstimate{CallCount: 1}); err != nil {
		return nil, err
	}
	prompt := strings.TrimSpace(input.Messages[0].Content)
	msg := llm.Message{Role: "user", Content: prompt}
	sources, err := s.temporaryEditSources(ctx, input, &msg)
	if input.ReleaseAttachmentSources != nil {
		input.ReleaseAttachmentSources()
	}
	if err != nil {
		return nil, err
	}
	runID := strings.TrimSpace(input.ClientRunID)
	assistant := model.Message{PublicID: uuid.NewString(), UserID: input.UserID, RunID: runID, Role: "assistant", ContentType: "image", CreatedAt: started}
	user := model.Message{PublicID: uuid.NewString(), UserID: input.UserID, RunID: runID, Role: "user", ContentType: mediaImageUserContentType(MediaImageTaskType(input.TaskType)), Content: prompt, Status: "success", CreatedAt: started, UpdatedAt: started}
	var coord *appcm.RunCoordinator
	if s.moderationSvc != nil {
		coord = s.moderationSvc.BeginRun(ctx, appcm.RunMeta{UserID: input.UserID, RunID: runID, MessagePublicID: assistant.PublicID, Ephemeral: true})
		if coord != nil {
			if input.OnEvent != nil {
				coord.SetLiveEmitter(moderationLiveEmitter(input.OnEvent, input.UsageAuthorization))
			}
			coord.EnqueueInputText(prompt)
			coord.EnqueueInputImageSources(sources)
		}
	}
	request := enforceTemporaryGenerateInput(llm.GenerateInput{RequestID: input.RequestID, Messages: []llm.Message{msg}, Options: options})
	output, err := s.generateMediaImage(ctx, rc, route.ModelCapabilitiesJSON, request, input.OnEvent)
	if err != nil {
		coord.WaitInputOnly(ctx)
		if ctx.Err() != nil {
			return nil, ErrMessageGenerationCanceled
		}
		s.routeResolver.MarkRouteFailure(ctx, route, err)
		return nil, wrapUpstreamRequestError(err)
	}
	s.routeResolver.MarkRouteSuccess(ctx, route)
	usage := mediaOutputUsage(output)
	// 已发生上游调用。无效图片和下载失败仍按普通图片任务的规则结算。
	images, err := s.temporaryImageResults(ctx, output, mediaArtifactSourceFor(route))
	if err != nil {
		coord.WaitInputOnly(ctx)
		return buildFailedMediaBillingResult(failedMediaBillingResultInput{
			UserMessage: &user, AssistantMessage: &assistant, Route: *route, EffectiveOptions: options, Usage: usage, StartedAt: started, Failure: err, Billable: true,
		}), err
	}
	user.InputTokens = usage.InputTokens
	user.CacheReadTokens = usage.CacheReadTokens
	user.CacheWriteTokens = usage.CacheWriteTokens
	user.TokenUsage = usage.InputTokens + usage.CacheReadTokens + usage.CacheWriteTokens
	assistant.Status = "success"
	assistant.UpdatedAt = time.Now()
	assistant.OutputTokens = usage.OutputTokens
	assistant.ReasoningTokens = usage.ReasoningTokens
	assistant.TokenUsage = usage.OutputTokens + usage.ReasoningTokens
	assistant.LatencyMS = time.Since(started).Milliseconds()
	result := &SendMessageResult{
		UserMessage: user, AssistantMessage: assistant, Billable: true, LLMCallCount: 1,
		UpstreamID: route.UpstreamID, UpstreamName: route.UpstreamName, PlatformModelName: route.PlatformModelName,
		RoutedBindingCode: route.BindingCode, UpstreamModelName: route.UpstreamModel, UpstreamProtocol: route.Protocol,
		EffectiveOptions: options, UsageSpeed: usage.Speed, UsageServiceTier: usage.ServiceTier, RawUsageJSON: usage.RawUsageJSON,
		CacheWrite5mTokens: usage.CacheWrite5mTokens, CacheWrite1hTokens: usage.CacheWrite1hTokens, LatencyMS: assistant.LatencyMS, StartedAt: started,
	}
	if coord != nil {
		applyBarrierOutcome(result, coord.AfterGeneration(ctx, output.Text, images))
	}
	if result.IsModerationBlocked() {
		return result, nil
	}
	return result, emitTemporaryImages(ctx, input.OnEvent, images)
}

func (s *Service) temporaryEditSources(ctx context.Context, input TemporaryChatInput, msg *llm.Message) ([]appcm.OutputImageSource, error) {
	if len(input.Attachments) == 0 {
		return nil, nil
	}
	if s.uploadSvc == nil {
		return nil, ErrInvalidFileReference
	}
	if maxFiles := s.cfg.Snapshot().MaxMessageFiles; maxFiles > 0 && len(input.Attachments) > maxFiles {
		return nil, ErrTooManyMessageFiles
	}
	msg.Parts = []llm.ContentPart{{Kind: llm.ContentPartText, Text: msg.Content}}
	msg.Content = ""
	var images []appcm.OutputImageSource
	total := 0
	for _, item := range input.Attachments {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file, err := s.uploadSvc.PrepareTemporaryFile(ctx, appupload.TemporaryFileInput{FileName: item.FileName, MimeType: item.MimeType, DeclaredSize: item.DeclaredSize, Reader: item.Reader})
		if err != nil {
			return nil, err
		}
		if file.FileCategory != "image" || file.SizeBytes > maxGeneratedImageBytes {
			file.Cleanup()
			return nil, ErrMediaImageEditInputInvalid
		}
		data, err := os.ReadFile(file.AbsolutePath)
		file.Cleanup()
		if err != nil {
			return nil, ErrFileNotFound
		}
		data, mime, err := normalizeMediaImageEditInput(data, file.DetectedMIME)
		if err != nil {
			return nil, ErrMediaImageEditInputInvalid
		}
		total += len(data)
		if total > maxGeneratedImageBytes {
			return nil, ErrFileTooLarge
		}
		msg.Parts = append(msg.Parts, llm.ContentPart{Kind: llm.ContentPartImage, Data: data, MimeType: mime, FileName: mediaImageEditInputFileName(file.FileName, mime)})
		images = append(images, appcm.OutputImageSource{FileID: file.FileID, Data: data, MimeType: mime})
	}
	return images, nil
}

func (s *Service) temporaryImageResults(ctx context.Context, output *llm.GenerateOutput, source mediaArtifactSource) ([]appcm.OutputImageSource, error) {
	if output == nil || len(output.GeneratedImages) == 0 {
		return nil, ErrUpstreamEmptyResponse
	}
	if len(output.GeneratedImages) > maxConversationImageContextCount {
		return nil, ErrTooManyMessageFiles
	}
	images := make([]appcm.OutputImageSource, 0, len(output.GeneratedImages))
	total := 0
	for _, image := range output.GeneratedImages {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		data, mime, err := s.readGeneratedImage(ctx, image, source)
		if err != nil {
			return nil, err
		}
		total += len(data)
		if total > maxGeneratedImageBytes {
			return nil, ErrFileTooLarge
		}
		images = append(images, appcm.OutputImageSource{FileID: "temporary_" + uuid.NewString(), Data: data, MimeType: mime})
	}
	return images, nil
}

// 每个 NDJSON 事件最多携带 256 KiB base64。未完成的流不应显示任何图片。
func emitTemporaryImages(ctx context.Context, emit func(string, map[string]any) error, images []appcm.OutputImageSource) error {
	if emit == nil {
		return nil
	}
	const block = 192 * 1024
	for i, image := range images {
		for offset := 0; offset < len(image.Data); offset += block {
			if err := ctx.Err(); err != nil {
				return err
			}
			end := min(offset+block, len(image.Data))
			if err := emit("temporary_image_chunk", map[string]any{
				"index": i, "mime_type": image.MimeType, "b64_json": base64.StdEncoding.EncodeToString(image.Data[offset:end]), "last": end == len(image.Data),
			}); err != nil {
				return err
			}
		}
	}
	return nil
}
