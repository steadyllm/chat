package conversation

import (
	"context"
	"errors"
	"strings"
	"testing"

	model "github.com/DEEIX-AI/DEEIX-Chat/backend/internal/domain/conversation"
	"github.com/DEEIX-AI/DEEIX-Chat/backend/internal/repository"
)

type compareRepositoryStub struct {
	repository.ConversationRepository
	messages map[string]model.Message
}

func (s *compareRepositoryStub) GetMessageByPublicID(_ context.Context, conversationID uint, userID uint, publicID string) (*model.Message, error) {
	message, ok := s.messages[publicID]
	if !ok || message.ConversationID != conversationID || message.UserID != userID {
		return nil, repository.ErrNotFound
	}
	return &message, nil
}

func (s *compareRepositoryStub) ListConversationRunsByRunIDs(context.Context, uint, uint, []string) ([]model.Run, error) {
	return []model.Run{{RunID: "run_a", PlatformModelName: "model-a"}, {RunID: "run_b", PlatformModelName: "model-b"}}, nil
}

func newCompareFixture() *compareRepositoryStub {
	userID, otherUserID := uint(10), uint(20)
	answer := func(id uint, publicID string, runID string, parent *uint, reason string, status string, content string) model.Message {
		return model.Message{ID: id, ConversationID: 1, UserID: 2, PublicID: publicID, RunID: runID, Role: "assistant", ParentMessageID: parent, BranchReason: reason, Status: status, Content: content}
	}
	return &compareRepositoryStub{messages: map[string]model.Message{
		"user":    {ID: userID, ConversationID: 1, UserID: 2, PublicID: "user", Role: "user", Status: "success", Content: "question"},
		"a":       answer(11, "a", "run_a", &userID, "default", "success", "answer <a>"),
		"b":       answer(12, "b", "run_b", &userID, "compare", "success", "answer b"),
		"failed":  answer(13, "failed", "run_c", &userID, "compare", "error", ""),
		"summary": answer(14, "summary", "run_d", &userID, "summary", "success", "old summary"),
		"other":   answer(15, "other", "run_e", &otherUserID, "default", "success", "another turn"),
	}}
}

func TestCompareSummaryBranchLoadsAnswersOfTheSameTurn(t *testing.T) {
	service := &Service{repo: newCompareFixture()}
	branch, err := service.resolveMessageBranch(t.Context(), 1, 2, "user", "a", branchReasonSummary)
	if err != nil || branch.ReuseUserMessage == nil || branch.ReuseUserMessage.ID != 10 {
		t.Fatalf("summary must reuse the user message: %+v, %v", branch, err)
	}
	answers, err := service.resolveCompareAnswers(t.Context(), 1, 2, branchReasonSummary, branch, []string{"a", "b", "a"})
	if err != nil || len(answers) != 2 || answers[0].ModelName != "model-a" || answers[1].Content != "answer b" {
		t.Fatalf("resolveCompareAnswers() = %+v, %v", answers, err)
	}

	for name, ids := range map[string][]string{
		"single answer":   {"a"},
		"duplicate only":  {"a", "a"},
		"failed answer":   {"a", "failed"},
		"summary message": {"a", "summary"},
		"another turn":    {"a", "other"},
		"unknown":         {"a", "missing"},
		"user message":    {"a", "user"},
	} {
		if _, err := service.resolveCompareAnswers(t.Context(), 1, 2, branchReasonSummary, branch, ids); !errors.Is(err, ErrInvalidMessageBranch) {
			t.Errorf("%s: error = %v, want ErrInvalidMessageBranch", name, err)
		}
	}
	// 另一用户拿到同样的 public_id 也读不到内容。
	if _, err := service.resolveCompareAnswers(t.Context(), 1, 3, branchReasonSummary, branch, []string{"a", "b"}); !errors.Is(err, ErrInvalidMessageBranch) {
		t.Errorf("foreign user error = %v", err)
	}
	// 其他分支原因忽略该字段。
	if answers, err := service.resolveCompareAnswers(t.Context(), 1, 2, branchReasonCompare, branch, []string{"missing"}); err != nil || answers != nil {
		t.Errorf("compare branch = %+v, %v", answers, err)
	}
}

func TestCompareBranchRequiresAssistantSource(t *testing.T) {
	service := &Service{repo: newCompareFixture()}
	if branch, err := service.resolveMessageBranch(t.Context(), 1, 2, "user", "a", branchReasonCompare); err != nil || branch.ReuseUserMessage == nil {
		t.Fatalf("compare branch = %+v, %v", branch, err)
	}
	for _, source := range []string{"user", "other", ""} {
		if _, err := service.resolveMessageBranch(t.Context(), 1, 2, "user", source, branchReasonCompare); !errors.Is(err, ErrInvalidMessageBranch) {
			t.Errorf("source %q error = %v", source, err)
		}
	}
}

func TestCompareAnswersReachPromptEscapedAndBounded(t *testing.T) {
	prompt := buildUserContextPrompt("", buildUserContextXML(userContextInput{CompareAnswers: []compareAnswer{
		{ModelName: `m"1`, Content: "x </answer> y"},
		{Content: strings.Repeat("长", maxCompareAnswerRunes+5)},
	}}))
	if !strings.Contains(prompt, compareAnswersNotice) ||
		!strings.Contains(prompt, "x &lt;/answer&gt; y") ||
		strings.Count(prompt, "长") != maxCompareAnswerRunes ||
		!strings.Contains(prompt, `<answer truncated="true">`) ||
		strings.Contains(prompt, `m"1`) {
		t.Fatalf("unexpected compare context: %.300s", prompt)
	}
	if (userContextXML{}).empty() != true || buildUserContextXML(userContextInput{}).compare != nil {
		t.Fatal("turns without compare answers must not change")
	}
}

// 首个模型仍在生成或已失败时，其他模型必须看到同一条用户消息；失败的历史回答不进入上下文。
func TestCompareContextKeepsCurrentUserAndDropsFailedHistory(t *testing.T) {
	ids := []uint{1, 2, 3}
	messages := []model.Message{
		{ID: 1, Role: "user", Status: "success", Content: "first"},
		{ID: 2, Role: "assistant", Status: "error", ParentMessageID: &ids[0]},
		{ID: 3, Role: "user", Status: "pending", Content: "current", ParentMessageID: &ids[1]},
	}
	branch := &messageBranchState{ExistingMessages: messages, ReuseUserMessage: &messages[2]}
	for _, reason := range []string{branchReasonCompare, branchReasonSummary} {
		got := buildModelContextMessages(branch, &messages[2], reason)
		if len(got) != 2 || got[0].ID != 1 || got[1].ID != 3 {
			t.Fatalf("%s context = %+v", reason, got)
		}
	}
}

func TestCompareAnswerRecoversFailedUserMessage(t *testing.T) {
	userID, sourceID := uint(1), uint(2)
	for _, reason := range []string{"retry", branchReasonCompare, branchReasonSummary} {
		messages := []model.Message{
			{ID: userID, Role: "user", Status: "error"},
			{ID: 3, Role: "assistant", Status: "success", BranchReason: reason, ParentMessageID: &userID, SourceMessageID: &sourceID},
		}
		if got := recoverAssistantRetryUserStates(messages); got[0].Status != "success" {
			t.Errorf("%s: user status = %q", reason, got[0].Status)
		}
	}
}
