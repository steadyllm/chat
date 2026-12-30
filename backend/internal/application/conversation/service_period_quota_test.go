package conversation

import (
	"context"
	"strings"
	"testing"
	"time"

	appbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/billing"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/application/channel"
	domainbilling "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/billing"
	model "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/conversation"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/infra/config"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/ports/llm"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
)

type periodPricingRepo struct{ repository.BillingRepository }

func (periodPricingRepo) RaiseUsageBalanceReservation(context.Context, uint, string, int64, int64) (int64, int64, error) {
	return 0, 0, repository.ErrQuotaExceeded
}

func (periodPricingRepo) GetModelPricing(context.Context, string) (*domainbilling.ModelPricing, error) {
	return &domainbilling.ModelPricing{
		InputNanousdPerMTokens:  8_000_000_000,
		OutputNanousdPerMTokens: 40_000_000_000,
	}, nil
}

func (periodPricingRepo) ListSubscriptionEntitlementsByUserIDs(context.Context, []uint, time.Time) ([]domainbilling.Subscription, error) {
	return nil, nil
}

func (periodPricingRepo) ListPlansByIDs(context.Context, []uint) ([]domainbilling.Plan, error) {
	return nil, nil
}

type oversizedGateway struct{ temporaryLLMGatewayStub }

func (g *oversizedGateway) Generate(_ context.Context, _ llm.RouteConfig, in llm.GenerateInput) (*llm.GenerateOutput, error) {
	g.inputs = append(g.inputs, in)
	return &llm.GenerateOutput{Text: strings.Repeat("x", 400), Usage: llm.Usage{InputTokens: 317021, OutputTokens: 100}}, nil
}

func (g *oversizedGateway) GenerateStream(_ context.Context, _ llm.RouteConfig, in llm.GenerateInput, emit func(llm.GenerateStreamEvent) error) (*llm.GenerateOutput, error) {
	g.inputs = append(g.inputs, in)
	return nil, emit(llm.GenerateStreamEvent{Delta: strings.Repeat("x", 400)})
}

func TestPeriodOrdinaryGenerationStopsBeforeOversizedFirstChunk(t *testing.T) {
	for _, stream := range []bool{false, true} {
		gateway := &oversizedGateway{}
		s := &Service{llmClient: gateway, billingSvc: appbilling.NewService(periodPricingRepo{})}
		auth := &domainbilling.UsageAuthorization{Mode: "period", Reservation: &domainbilling.UsageBalanceReservation{
			UserID: 1, Mode: "period", PeriodCreditNanousd: 200_000,
		}}
		in := llm.GenerateInput{Messages: []llm.Message{{Role: "user", Content: "hello"}}}
		route := &channel.ResolvedRoute{PlatformModelName: "chat", UpstreamModel: "chat", Protocol: llm.AdapterOpenAIChatCompletions}
		err := s.ensureUsageBudgetCoversEstimate(t.Context(), auth, route, nil, usageBudgetEstimate{generation: &in, InputTokens: 10})
		if err != nil {
			t.Fatal(err)
		}
		runner := messageGenerationRunner{
			service: s, input: SendMessageInput{UsageAuthorization: auth},
			usage: &messageUsageAccumulator{}, maxLLMCalls: 3, preferStream: stream,
			routeConfig: llm.RouteConfig{Protocol: route.Protocol},
			onDelta:     func(string) error { t.Fatal("excess chunk reached user"); return nil },
		}
		_, err = runner.generate(t.Context(), in, in.Messages)
		if !isQuotaStop(err) || !llm.RequestWasAccepted(err) || len(gateway.inputs) != 1 || messageRequestMaxOutputTokens(gateway.inputs[0].Options) != 3 {
			t.Fatalf("stream=%t, input=%+v err=%v", stream, gateway.inputs, err)
		}
		out, _ := runner.usage.interruptedOutputTokens()
		if out != 100 || (!stream && runner.usage.usage().InputTokens != 317021) || !shouldPersistInterruptedMessageGeneration(persistInterruptedMessageGenerationInput{
			Error: err, UserMessage: &model.Message{}, AssistantMessage: &model.Message{}, Usage: runner.usage.usage(), EstimatedOutputTokens: out,
		}) {
			t.Fatalf("lost interrupted usage: %+v", runner.usage)
		}
	}
}

func TestPeriodTemporaryGenerationEnforcesBudgetWithoutHistory(t *testing.T) {
	gateway := &oversizedGateway{}
	service := &Service{
		cfg: config.NewRuntime(config.Config{
			ModelOptionPolicyMode:   modelOptionPolicyAllowlist,
			ModelOptionAllowedPaths: config.DefaultModelOptionAllowedPathsJSON(),
			ModelOptionDeniedPaths:  config.DefaultModelOptionDeniedPathsJSON(),
		}),
		routeResolver: &textTaskRouteResolverStub{routes: map[string]*channel.ResolvedRoute{
			"chat": {PlatformModelName: "chat", UpstreamModel: "chat", Protocol: llm.AdapterOpenAIChatCompletions},
		}},
		billingSvc: appbilling.NewService(periodPricingRepo{}),
		llmClient:  gateway,
	}
	auth := &domainbilling.UsageAuthorization{Mode: "period", Reservation: &domainbilling.UsageBalanceReservation{UserID: 1, Mode: "period", PeriodCreditNanousd: 1}}
	input := TemporaryChatInput{UserID: 1, SessionID: "temporary-session", ClientRunID: "temporary-run", Model: "chat",
		Messages: []TemporaryChatMessage{{Role: "user", Content: "hello"}}, UsageAuthorization: auth}
	if _, err := service.StreamTemporaryChat(t.Context(), input, nil); !isQuotaStop(err) || len(gateway.inputs) != 0 {
		t.Fatalf("over-budget prompt sent: %v, %d calls", err, len(gateway.inputs))
	}
	auth.Reservation.PeriodCreditNanousd = 2_000_000
	result, err := service.StreamTemporaryChat(t.Context(), input, func(string) error { t.Fatal("excess text reached user"); return nil })
	if !isQuotaStop(err) || len(gateway.inputs) != 1 || result == nil || !result.Billable || result.AssistantMessage.Content != "" || result.AssistantMessage.ID != 0 || result.AssistantMessage.OutputTokens != 100 || result.UsageSource != "estimated" {
		t.Fatalf("interrupted temporary result: %+v err=%v", result, err)
	}
	if limit := messageRequestMaxOutputTokens(gateway.inputs[0].Options); limit <= 0 || limit >= 50 {
		t.Fatalf("missing output cap for temporary request: %d", limit)
	}
}

type internalPeriodRepo struct {
	periodPricingRepo
	held     int64
	released string
}

func (*internalPeriodRepo) GetBillingMode(context.Context) (string, error) { return "period", nil }
func (*internalPeriodRepo) GetBillingPrepaidAmountNanousd(context.Context) (int64, error) {
	return 1, nil
}
func (*internalPeriodRepo) GetActivePlanByCode(context.Context, string) (*domainbilling.Plan, error) {
	return &domainbilling.Plan{Code: "free", PeriodCreditNanousd: 1_000_000_000}, nil
}
func (r *internalPeriodRepo) ReserveUsageBalance(_ context.Context, req domainbilling.UsageBalanceReservationRequest) (*domainbilling.UsageBalanceReservation, error) {
	return &domainbilling.UsageBalanceReservation{Mode: req.Mode, UserID: req.UserID, RefNo: req.RefNo, PeriodCreditNanousd: r.held}, nil
}
func (r *internalPeriodRepo) ReleaseUsageBalanceReservation(_ context.Context, _ uint, ref string) error {
	r.released = ref
	return nil
}

func TestPeriodInternalGenerationLimitsOrReleases(t *testing.T) {
	repo := &internalPeriodRepo{held: 1}
	s := &Service{billingSvc: appbilling.NewService(repo)}
	route := &channel.ResolvedRoute{PlatformModelName: "chat", UpstreamModel: "chat", Protocol: llm.AdapterOpenAIChatCompletions}
	in := llm.GenerateInput{Messages: []llm.Message{{Role: "user", Content: "hello"}}}
	if auth, err := s.authorizeBasicServiceUsage(t.Context(), 1, route, "compact", &in); !isQuotaStop(err) || auth != nil || !strings.HasPrefix(repo.released, "basic_compact_") {
		t.Fatalf("expected rejected and released compact, got %+v %v %q", auth, err, repo.released)
	}
	repo.held = 2_000_000
	auth, err := s.authorizeBasicServiceUsage(t.Context(), 1, route, "title", &in)
	if err != nil || !auth.HasPeriodReservation() || auth.PeriodOutputLimit <= 0 || auth.PeriodOutputLimit >= 50 || messageRequestMaxOutputTokens(in.Options) != auth.PeriodOutputLimit {
		t.Fatalf("missing title cap: %+v %v", auth, err)
	}
}

func TestPeriodStreamFinalUsageDoesNotDoubleCount(t *testing.T) {
	runner := &messageGenerationRunner{usage: &messageUsageAccumulator{}}
	call := &generationCall{runner: runner, meter: periodOutputMeter{limit: 3}, observation: &generationAttemptObservation{}}
	if call.meter.exceeded(llm.GenerateStreamEvent{Delta: "12345678"}) {
		t.Fatal("unexpected quota stop before final response")
	}
	if err := call.checkResponseBudget(&llm.GenerateOutput{Text: "12345678"}); err != nil {
		t.Fatalf("repeated final text double counted: %v", err)
	}
	call.streamUsage = llm.Usage{InputTokens: 10, OutputTokens: 2}
	runner.usage.addObservedUsage(call.streamUsage)
	if err := call.checkResponseBudget(&llm.GenerateOutput{Text: "12345678", Usage: llm.Usage{InputTokens: 317021, OutputTokens: 100}}); !isQuotaStop(err) {
		t.Fatalf("missed final usage: %v", err)
	}
	if got := runner.usage.usage(); got.InputTokens != 317021 || got.OutputTokens != 100 {
		t.Fatalf("duplicate usage: %+v", got)
	}
}

func TestPeriodMeterRepricesUnexpectedInputBeforeForwarding(t *testing.T) {
	s := &Service{billingSvc: appbilling.NewService(periodPricingRepo{})}
	route := &channel.ResolvedRoute{PlatformModelName: "chat", UpstreamModel: "chat", Protocol: llm.AdapterOpenAIChatCompletions}
	in := llm.GenerateInput{Messages: []llm.Message{{Role: "user", Content: "hello"}}}
	auth := &domainbilling.UsageAuthorization{Mode: "period", Reservation: &domainbilling.UsageBalanceReservation{
		UserID: 1, Mode: "period", PeriodCreditNanousd: 1_000_000_000,
	}}
	if err := s.ensureUsageBudgetCoversEstimate(t.Context(), auth, route, nil, usageBudgetEstimate{generation: &in, InputTokens: 7134}); err != nil {
		t.Fatal(err)
	}
	usage := llm.Usage{InputTokens: 317021, OutputTokens: 1}
	m := s.periodCallMeter(t.Context(), auth, route, in, llm.Usage{})
	if !m.exceeded(llm.GenerateStreamEvent{Delta: "x", Usage: usage}) {
		t.Fatal("unexpected input exceeded the whole subscription before the first visible token")
	}
	if !m.exceededResponse(&llm.GenerateOutput{Text: "x", Usage: usage}) {
		t.Fatal("missed excess input in a non-streaming response")
	}
	if auth.EstimatedInputTokens != 7134 {
		t.Fatal("lost original estimate")
	}
}
