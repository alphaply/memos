package api

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/usememos/memos/internal/ratelimit"
	apipb "github.com/usememos/memos/proto/gen/api"
	"github.com/usememos/memos/provider/ai"
	"github.com/usememos/memos/store"
)

const (
	maxInsightsMemoCount      = 60
	maxAskMemosCount          = 40
	maxAskMemosCandidates     = 1000
	maxInsightsPromptBytes    = 24 * 1024
	maxInsightsCustomPrompt   = 500
	maxAskMemosQuestionLength = 2000
	maxInsightsTagLength      = 256
)

// GenerateInsights creates an insights report from the caller's memos.
func (s *APIService) GenerateInsights(ctx context.Context, req *apipb.GenerateInsightsRequest) (*apipb.GenerateInsightsResponse, error) {
	user, err := s.fetchCurrentUser(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to get current user")
	}
	if user == nil {
		return nil, status.Errorf(codes.Unauthenticated, "user not authenticated")
	}
	timeRange, ok := normalizeInsightsTimeRange(req.GetTimeRange(), "month")
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "time_range must be week, month, quarter, or all")
	}
	tag, ok := normalizeInsightsTag(req.GetTag())
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "tag must be at most %d characters", maxInsightsTagLength)
	}
	customPrompt := strings.TrimSpace(req.GetCustomPrompt())
	if utf8.RuneCountInString(customPrompt) > maxInsightsCustomPrompt {
		return nil, status.Errorf(codes.InvalidArgument, "custom_prompt must be at most %d characters", maxInsightsCustomPrompt)
	}
	setting, err := s.Store.GetInstanceAISetting(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to get AI settings")
	}
	cfg := setting.GetTextGeneration()
	if cfg.GetProviderId() == "" || cfg.GetModel() == "" {
		return nil, status.Errorf(codes.FailedPrecondition, "text generation is not configured")
	}
	provider, err := s.resolveAIProvider(setting, cfg.ProviderId)
	if err != nil {
		return nil, err
	}
	memos, err := s.listInsightsMemos(ctx, user.ID, timeRange, tag, maxInsightsMemoCount)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list memos")
	}
	insightMemos := buildInsightMemos(memos, maxInsightsMemoCount, maxInsightsPromptBytes)
	if len(insightMemos) == 0 {
		return nil, status.Errorf(codes.FailedPrecondition, "no memos found for the selected filters")
	}
	// Charged last, so only a request that reaches the provider spends the budget.
	if err := s.throttleAndCharge(ratelimit.ScopeSuggestTagsUser, userKey(user.ID), 1); err != nil {
		return nil, err
	}
	report, err := ai.GenerateInsights(ctx, provider, cfg.Model, insightMemos, customPrompt)
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		failure := ai.ClassifyFailure(err)
		logAIFailure("generate_insights", provider, cfg.Model, failure)
		return nil, newAIFailureError("failed to generate insights: ", provider, failure)
	}
	topics := make([]*apipb.InsightTopic, 0, len(report.Topics))
	for _, topic := range report.Topics {
		topics = append(topics, &apipb.InsightTopic{
			Title:            topic.Title,
			Summary:          topic.Summary,
			RelatedMemoNames: topic.RelatedMemoNames,
		})
	}
	return &apipb.GenerateInsightsResponse{
		Overview:            report.Overview,
		Topics:              topics,
		ReflectionQuestions: report.ReflectionQuestions,
		AnalyzedMemoCount:   int32(len(insightMemos)),
		ReferencedMemos:     buildReferencedMemos(reportReferencedMemoNames(report), memos),
	}, nil
}

// streamGenerateInsights streams staged progress and the completed insights report.
func (s *APIService) streamGenerateInsights(ctx context.Context, req *apipb.GenerateInsightsRequest, send func(*apipb.StreamGenerateInsightsResponse) error) error {
	user, err := s.fetchCurrentUser(ctx)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get current user")
	}
	if user == nil {
		return status.Errorf(codes.Unauthenticated, "user not authenticated")
	}
	timeRange, ok := normalizeInsightsTimeRange(req.GetTimeRange(), "month")
	if !ok {
		return status.Errorf(codes.InvalidArgument, "time_range must be week, month, quarter, or all")
	}
	tag, ok := normalizeInsightsTag(req.GetTag())
	if !ok {
		return status.Errorf(codes.InvalidArgument, "tag must be at most %d characters", maxInsightsTagLength)
	}
	customPrompt := strings.TrimSpace(req.GetCustomPrompt())
	if utf8.RuneCountInString(customPrompt) > maxInsightsCustomPrompt {
		return status.Errorf(codes.InvalidArgument, "custom_prompt must be at most %d characters", maxInsightsCustomPrompt)
	}
	setting, err := s.Store.GetInstanceAISetting(ctx)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get AI settings")
	}
	cfg := setting.GetTextGeneration()
	if cfg.GetProviderId() == "" || cfg.GetModel() == "" {
		return status.Errorf(codes.FailedPrecondition, "text generation is not configured")
	}
	provider, err := s.resolveAIProvider(setting, cfg.ProviderId)
	if err != nil {
		return err
	}
	if err := send(&apipb.StreamGenerateInsightsResponse{Stage: "loading"}); err != nil {
		return err
	}
	memos, err := s.listInsightsMemos(ctx, user.ID, timeRange, tag, maxInsightsMemoCount)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to list memos")
	}
	insightMemos := buildInsightMemos(memos, maxInsightsMemoCount, maxInsightsPromptBytes)
	if len(insightMemos) == 0 {
		return status.Errorf(codes.FailedPrecondition, "no memos found for the selected filters")
	}
	// Charged last, so only a request that reaches the provider spends the budget.
	if err := s.throttleAndCharge(ratelimit.ScopeSuggestTagsUser, userKey(user.ID), 1); err != nil {
		return err
	}
	analyzed := int32(len(insightMemos))
	if err := send(&apipb.StreamGenerateInsightsResponse{Stage: "analyzing", AnalyzedMemoCount: analyzed}); err != nil {
		return err
	}
	var (
		sendErr       error
		receivedChars int32
	)
	report, err := ai.StreamGenerateInsights(ctx, provider, cfg.Model, insightMemos, customPrompt, func(received int) error {
		receivedChars = int32(received)
		err := send(&apipb.StreamGenerateInsightsResponse{
			Stage:             "generating",
			AnalyzedMemoCount: analyzed,
			ReceivedChars:     receivedChars,
		})
		if err != nil {
			sendErr = err
		}
		return err
	})
	if err != nil {
		if sendErr != nil {
			return sendErr
		}
		if ctx.Err() != nil {
			return status.FromContextError(ctx.Err()).Err()
		}
		failure := ai.ClassifyFailure(err)
		logAIFailure("stream_generate_insights", provider, cfg.Model, failure)
		return newAIFailureError("failed to generate insights: ", provider, failure)
	}
	topics := make([]*apipb.InsightTopic, 0, len(report.Topics))
	for _, topic := range report.Topics {
		topics = append(topics, &apipb.InsightTopic{
			Title:            topic.Title,
			Summary:          topic.Summary,
			RelatedMemoNames: topic.RelatedMemoNames,
		})
	}
	return send(&apipb.StreamGenerateInsightsResponse{
		Stage:             "done",
		AnalyzedMemoCount: analyzed,
		ReceivedChars:     receivedChars,
		Report: &apipb.GenerateInsightsResponse{
			Overview:            report.Overview,
			Topics:              topics,
			ReflectionQuestions: report.ReflectionQuestions,
			AnalyzedMemoCount:   analyzed,
			ReferencedMemos:     buildReferencedMemos(reportReferencedMemoNames(report), memos),
		},
	})
}

// AskMemos answers a question from the caller's memos.
func (s *APIService) AskMemos(ctx context.Context, req *apipb.AskMemosRequest) (*apipb.AskMemosResponse, error) {
	user, err := s.fetchCurrentUser(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to get current user")
	}
	if user == nil {
		return nil, status.Errorf(codes.Unauthenticated, "user not authenticated")
	}
	question := strings.TrimSpace(req.GetQuestion())
	if question == "" || utf8.RuneCountInString(question) > maxAskMemosQuestionLength {
		return nil, status.Errorf(codes.InvalidArgument, "provide a nonempty question of at most %d characters", maxAskMemosQuestionLength)
	}
	timeRange, ok := normalizeInsightsTimeRange(req.GetTimeRange(), "all")
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "time_range must be week, month, quarter, or all")
	}
	tag, ok := normalizeInsightsTag(req.GetTag())
	if !ok {
		return nil, status.Errorf(codes.InvalidArgument, "tag must be at most %d characters", maxInsightsTagLength)
	}
	setting, err := s.Store.GetInstanceAISetting(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to get AI settings")
	}
	cfg := setting.GetTextGeneration()
	if cfg.GetProviderId() == "" || cfg.GetModel() == "" {
		return nil, status.Errorf(codes.FailedPrecondition, "text generation is not configured")
	}
	provider, err := s.resolveAIProvider(setting, cfg.ProviderId)
	if err != nil {
		return nil, err
	}
	memos, err := s.listInsightsMemos(ctx, user.ID, timeRange, tag, maxAskMemosCandidates)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "failed to list memos")
	}
	ranked := rankAskMemos(question, memos)
	askMemos := buildInsightMemos(ranked, maxAskMemosCount, maxInsightsPromptBytes)
	if len(askMemos) == 0 {
		return nil, status.Errorf(codes.FailedPrecondition, "no memos found for the selected filters")
	}
	// Charged last, so only a request that reaches the provider spends the budget.
	if err := s.throttleAndCharge(ratelimit.ScopeSuggestTagsUser, userKey(user.ID), 1); err != nil {
		return nil, err
	}
	result, err := ai.AskMemos(ctx, provider, cfg.Model, question, askMemos)
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		failure := ai.ClassifyFailure(err)
		logAIFailure("ask_memos", provider, cfg.Model, failure)
		return nil, newAIFailureError("failed to ask memos: ", provider, failure)
	}
	return &apipb.AskMemosResponse{
		Answer:              result.Answer,
		ReferencedMemoNames: result.ReferencedMemoNames,
		ReferencedMemos:     buildReferencedMemos(result.ReferencedMemoNames, memos),
	}, nil
}

// streamAskMemos streams the answer chunks and referenced memos for a question.
func (s *APIService) streamAskMemos(ctx context.Context, req *apipb.AskMemosRequest, send func(*apipb.StreamAskMemosResponse) error) error {
	user, err := s.fetchCurrentUser(ctx)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get current user")
	}
	if user == nil {
		return status.Errorf(codes.Unauthenticated, "user not authenticated")
	}
	question := strings.TrimSpace(req.GetQuestion())
	if question == "" || utf8.RuneCountInString(question) > maxAskMemosQuestionLength {
		return status.Errorf(codes.InvalidArgument, "provide a nonempty question of at most %d characters", maxAskMemosQuestionLength)
	}
	timeRange, ok := normalizeInsightsTimeRange(req.GetTimeRange(), "all")
	if !ok {
		return status.Errorf(codes.InvalidArgument, "time_range must be week, month, quarter, or all")
	}
	tag, ok := normalizeInsightsTag(req.GetTag())
	if !ok {
		return status.Errorf(codes.InvalidArgument, "tag must be at most %d characters", maxInsightsTagLength)
	}
	setting, err := s.Store.GetInstanceAISetting(ctx)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to get AI settings")
	}
	cfg := setting.GetTextGeneration()
	if cfg.GetProviderId() == "" || cfg.GetModel() == "" {
		return status.Errorf(codes.FailedPrecondition, "text generation is not configured")
	}
	provider, err := s.resolveAIProvider(setting, cfg.ProviderId)
	if err != nil {
		return err
	}
	if err := send(&apipb.StreamAskMemosResponse{Stage: "searching"}); err != nil {
		return err
	}
	memos, err := s.listInsightsMemos(ctx, user.ID, timeRange, tag, maxAskMemosCandidates)
	if err != nil {
		return status.Errorf(codes.Internal, "failed to list memos")
	}
	ranked := rankAskMemos(question, memos)
	askMemos := buildInsightMemos(ranked, maxAskMemosCount, maxInsightsPromptBytes)
	if len(askMemos) == 0 {
		return status.Errorf(codes.FailedPrecondition, "no memos found for the selected filters")
	}
	matched := int32(len(askMemos))
	if err := send(&apipb.StreamAskMemosResponse{Stage: "thinking", MatchedMemoCount: matched}); err != nil {
		return err
	}
	// Charged last, so only a request that reaches the provider spends the budget.
	if err := s.throttleAndCharge(ratelimit.ScopeSuggestTagsUser, userKey(user.ID), 1); err != nil {
		return err
	}
	var sendErr error
	result, err := ai.StreamAskMemos(ctx, provider, cfg.Model, question, askMemos, func(delta string) error {
		err := send(&apipb.StreamAskMemosResponse{Stage: "answering", MatchedMemoCount: matched, Delta: delta})
		if err != nil {
			sendErr = err
		}
		return err
	})
	if err != nil {
		if sendErr != nil {
			return sendErr
		}
		if ctx.Err() != nil {
			return status.FromContextError(ctx.Err()).Err()
		}
		failure := ai.ClassifyFailure(err)
		logAIFailure("stream_ask_memos", provider, cfg.Model, failure)
		return newAIFailureError("failed to ask memos: ", provider, failure)
	}
	return send(&apipb.StreamAskMemosResponse{
		Stage:            "done",
		MatchedMemoCount: matched,
		ReferencedMemos:  buildReferencedMemos(result.ReferencedMemoNames, memos),
	})
}

const referencedMemoSnippetRunes = 48

var (
	markdownImagePattern = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	markdownLinkPattern  = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
)

// buildReferencedMemo turns a memo into a readable reference: a plain-text
// snippet and the UTC date it was written.
func buildReferencedMemo(memo *store.Memo) *apipb.ReferencedMemo {
	if memo == nil {
		return nil
	}
	return &apipb.ReferencedMemo{
		Name:       buildMemoName(memo.UID),
		Snippet:    plainMemoSnippet(memo.Content),
		CreateTime: time.Unix(memo.CreatedTs, 0).UTC().Format("2006-01-02"),
	}
}

// buildReferencedMemos returns the readable references for names, in order,
// keeping only names that match a memo in memos.
func buildReferencedMemos(names []string, memos []*store.Memo) []*apipb.ReferencedMemo {
	byName := make(map[string]*store.Memo, len(memos))
	for _, memo := range memos {
		if memo != nil {
			byName[buildMemoName(memo.UID)] = memo
		}
	}
	refs := make([]*apipb.ReferencedMemo, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if seen[name] {
			continue
		}
		memo, ok := byName[name]
		if !ok {
			continue
		}
		seen[name] = true
		if ref := buildReferencedMemo(memo); ref != nil {
			refs = append(refs, ref)
		}
	}
	return refs
}

// reportReferencedMemoNames lists every unique memo name cited by the report's
// topics, in order.
func reportReferencedMemoNames(report *ai.InsightReport) []string {
	names := make([]string, 0, len(report.Topics))
	seen := make(map[string]bool)
	for _, topic := range report.Topics {
		for _, name := range topic.RelatedMemoNames {
			if seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}
	return names
}

// plainMemoSnippet strips Markdown syntax from memo content and returns one
// clean line truncated to referencedMemoSnippetRunes runes.
func plainMemoSnippet(content string) string {
	text := markdownImagePattern.ReplaceAllString(content, "")
	text = markdownLinkPattern.ReplaceAllString(text, "$1")
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			continue
		}
		for {
			trimmed := strings.TrimLeft(line, "#")
			if trimmed != line && (trimmed == "" || trimmed[0] == ' ' || trimmed[0] == '\t') {
				line = strings.TrimSpace(trimmed)
				continue
			}
			break
		}
		line = strings.TrimSpace(strings.TrimLeft(line, ">"))
		line = trimListPrefix(line)
		if line != "" {
			parts = append(parts, line)
		}
	}
	text = strings.Join(parts, " ")
	for _, marker := range []string{"**", "__", "~~", "*", "_", "`"} {
		text = strings.ReplaceAll(text, marker, "")
	}
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if len(runes) <= referencedMemoSnippetRunes {
		return text
	}
	return string(runes[:referencedMemoSnippetRunes-1]) + "…"
}

func trimListPrefix(line string) string {
	if len(line) >= 2 && (line[0] == '-' || line[0] == '*' || line[0] == '+') && (line[1] == ' ' || line[1] == '\t') {
		return strings.TrimSpace(line[2:])
	}
	index := 0
	for index < len(line) && line[index] >= '0' && line[index] <= '9' {
		index++
	}
	if index > 0 && index < len(line) && (line[index] == '.' || line[index] == ')') {
		return strings.TrimSpace(line[index+1:])
	}
	return line
}

func (s *APIService) listInsightsMemos(ctx context.Context, userID int32, timeRange, tag string, limit int) ([]*store.Memo, error) {
	normal := store.Normal
	find := &store.FindMemo{
		CreatorID:      &userID,
		RowStatus:      &normal,
		OrderByTimeAsc: false,
		Limit:          &limit,
	}
	conditions := make([]string, 0, 2)
	if tag != "" {
		encoded, err := json.Marshal(tag)
		if err != nil {
			return nil, err
		}
		conditions = append(conditions, fmt.Sprintf("tag in [%s]", encoded))
	}
	if cutoff := insightsTimeCutoff(timeRange, time.Now()); !cutoff.IsZero() {
		conditions = append(conditions, fmt.Sprintf("created_ts >= timestamp(%d)", cutoff.Unix()))
	}
	if len(conditions) > 0 {
		find.Filters = []string{strings.Join(conditions, " && ")}
	}
	return s.Store.ListMemos(ctx, find)
}

func normalizeInsightsTimeRange(value, fallback string) (string, bool) {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return fallback, true
	}
	switch value {
	case "week", "month", "quarter", "all":
		return value, true
	default:
		return "", false
	}
}

func normalizeInsightsTag(value string) (string, bool) {
	tag := strings.TrimPrefix(strings.TrimSpace(value), "#")
	tag = strings.TrimSpace(tag)
	if len(tag) > maxInsightsTagLength {
		return "", false
	}
	return tag, true
}

func insightsTimeCutoff(timeRange string, now time.Time) time.Time {
	switch timeRange {
	case "week":
		return now.AddDate(0, 0, -7)
	case "month":
		return now.AddDate(0, -1, 0)
	case "quarter":
		return now.AddDate(0, -3, 0)
	default:
		return time.Time{}
	}
}

func buildInsightMemos(memos []*store.Memo, maxMemos, maxBytes int) []ai.InsightMemo {
	result := make([]ai.InsightMemo, 0, min(len(memos), maxMemos))
	totalBytes := 0
	for _, memo := range memos {
		if memo == nil || len(result) >= maxMemos {
			break
		}
		content := strings.TrimSpace(memo.Content)
		if content == "" {
			continue
		}
		remaining := maxBytes - totalBytes
		if remaining <= 0 {
			break
		}
		if len(content) > remaining {
			content = truncateInsightText(content, remaining)
		}
		if content == "" {
			continue
		}
		result = append(result, ai.InsightMemo{
			Name:      buildMemoName(memo.UID),
			CreatedAt: time.Unix(memo.CreatedTs, 0).UTC().Format(time.RFC3339),
			Content:   content,
		})
		totalBytes += len(content)
	}
	return result
}

// truncateInsightText cuts text to at most maxBytes without splitting a UTF-8
// rune.
func truncateInsightText(text string, maxBytes int) string {
	if len(text) <= maxBytes {
		return text
	}
	if maxBytes <= 0 {
		return ""
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut])
}

func rankAskMemos(question string, memos []*store.Memo) []*store.Memo {
	keywords := questionKeywords(question)
	if len(keywords) == 0 {
		return memos
	}
	type scoredMemo struct {
		memo  *store.Memo
		score int
		index int
	}
	scored := make([]scoredMemo, 0, len(memos))
	for index, memo := range memos {
		if memo == nil {
			continue
		}
		content := strings.ToLower(memo.Content)
		score := 0
		for _, keyword := range keywords {
			if strings.Contains(content, keyword) {
				score++
			}
		}
		if memo.Payload != nil {
			for _, tag := range memo.Payload.GetTags() {
				lowerTag := strings.ToLower(tag)
				for _, keyword := range keywords {
					if lowerTag == keyword {
						score++
					}
				}
			}
		}
		scored = append(scored, scoredMemo{memo: memo, score: score, index: index})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].index < scored[j].index
	})
	ranked := make([]*store.Memo, 0, len(scored))
	for _, item := range scored {
		ranked = append(ranked, item.memo)
	}
	return ranked
}

var questionStopWords = map[string]bool{
	// English function words.
	"a": true, "about": true, "an": true, "and": true, "are": true, "as": true, "at": true, "be": true,
	"did": true, "do": true, "does": true, "for": true, "from": true, "had": true, "has": true, "have": true,
	"how": true, "i": true, "in": true, "is": true, "it": true, "me": true, "my": true, "of": true,
	"on": true, "or": true, "that": true, "the": true, "this": true, "to": true, "was": true, "were": true,
	"what": true, "when": true, "where": true, "which": true, "who": true, "why": true, "with": true,
	// Common Chinese particles.
	"的": true, "了": true, "在": true, "是": true, "我": true, "有": true, "和": true, "与": true,
	"及": true, "或": true, "你": true, "他": true, "她": true, "它": true, "们": true, "这": true,
	"那": true, "什": true, "么": true, "吗": true, "呢": true, "吧": true, "啊": true, "怎": true,
}

func questionKeywords(question string) []string {
	keywords := make([]string, 0, 16)
	seen := make(map[string]bool, 16)
	add := func(keyword string) {
		if keyword == "" || seen[keyword] {
			return
		}
		seen[keyword] = true
		keywords = append(keywords, keyword)
	}
	var word strings.Builder
	flushWord := func() {
		if word.Len() >= 2 {
			lower := word.String()
			if !questionStopWords[lower] {
				add(lower)
			}
		}
		word.Reset()
	}
	hanRun := make([]rune, 0, 8)
	flushHan := func() {
		for i, r := range hanRun {
			if questionStopWords[string(r)] {
				continue
			}
			add(string(r))
			if i+1 < len(hanRun) {
				add(string(hanRun[i : i+2]))
			}
		}
		hanRun = hanRun[:0]
	}
	for _, r := range strings.ToLower(question) {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			hanRun = append(hanRun, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushHan()
			word.WriteRune(r)
		default:
			flushWord()
			flushHan()
		}
	}
	flushWord()
	flushHan()
	return keywords
}
