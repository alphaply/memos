import { Button, Field, Input, Select, Tabs } from "@usememos/ui";
import { MessageCircleIcon, SparklesIcon, SquareIcon } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { MemoContentView } from "@/components/MemoEditor/view/MemoContentView";
import { parseReferencedMemos, ReferencedMemoChip, type ReferencedMemoMeta, toReferencedMemoMeta } from "@/components/ReferencedMemoChip";
import { aiServiceClient } from "@/connect";
import useCurrentUser from "@/hooks/useCurrentUser";
import { useTagCounts } from "@/hooks/useUserQueries";
import { handleError } from "@/lib/error";
import { showErrorToast } from "@/lib/toast";
import { cn } from "@/lib/utils";
import { useTranslate } from "@/utils/i18n";

type TimeRange = "week" | "month" | "quarter" | "all";
type InsightsTab = "insights" | "ask";

interface InsightsTopicEntry {
  title: string;
  summary: string;
  relatedMemoNames: string[];
}

interface CachedInsightsReport {
  overview: string;
  topics: InsightsTopicEntry[];
  reflectionQuestions: string[];
  analyzedMemoCount: number;
  referencedMemos: ReferencedMemoMeta[];
}

interface AskEntry {
  id: number;
  question: string;
  answer: string;
  referencedMemoNames: string[];
  referencedMemos: ReferencedMemoMeta[];
}

interface InsightsProgress {
  stage: "loading" | "analyzing" | "generating";
  analyzedMemoCount: number;
  receivedChars: number;
}

interface StreamingAsk {
  question: string;
  stage: "searching" | "thinking" | "answering";
  matchedMemoCount: number;
  answer: string;
}

const INSIGHTS_CACHE_PREFIX = "memos-ai-insights-report";

const STARTER_KEYS = ["insights.ask.starters.recent", "insights.ask.starters.takeaways", "insights.ask.starters.actions"] as const;

const readCachedReport = (key: string): CachedInsightsReport | null => {
  if (typeof window === "undefined") return null;
  try {
    const raw = window.localStorage.getItem(key);
    if (!raw) return null;
    const parsed = JSON.parse(raw) as Partial<CachedInsightsReport>;
    if (!parsed || typeof parsed.overview !== "string" || !Array.isArray(parsed.topics)) return null;
    return {
      overview: parsed.overview,
      topics: parsed.topics.filter(
        (topic): topic is InsightsTopicEntry =>
          !!topic && typeof topic.title === "string" && typeof topic.summary === "string" && Array.isArray(topic.relatedMemoNames),
      ),
      reflectionQuestions: Array.isArray(parsed.reflectionQuestions)
        ? parsed.reflectionQuestions.filter((question): question is string => typeof question === "string")
        : [],
      analyzedMemoCount: typeof parsed.analyzedMemoCount === "number" ? parsed.analyzedMemoCount : 0,
      referencedMemos: parseReferencedMemos(parsed.referencedMemos),
    };
  } catch {
    return null;
  }
};

const writeCachedReport = (key: string, report: CachedInsightsReport): void => {
  if (typeof window === "undefined") return;
  try {
    window.localStorage.setItem(key, JSON.stringify(report));
  } catch {
    // Keep the report in memory when storage is unavailable.
  }
};

const insightsProgressPercent = (progress: InsightsProgress): number => {
  if (progress.stage === "loading") return 12;
  if (progress.stage === "analyzing") return 28;
  return Math.min(92, 30 + Math.round(progress.receivedChars / 4));
};

const MemoLinks = ({ names, referencedMemos, label }: { names: string[]; referencedMemos: ReferencedMemoMeta[]; label?: string }) => {
  const t = useTranslate();
  if (names.length === 0) return null;
  const byName = new Map(referencedMemos.map((memo) => [memo.name, memo]));
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <span className="mu-caption text-mu-text-secondary">{label ?? t("insights.related-memos")}</span>
      {names.map((name) => (
        <ReferencedMemoChip key={name} name={name} meta={byName.get(name)} />
      ))}
    </div>
  );
};

const ProgressStep = ({ label, active }: { label: string; active: boolean }) => (
  <li className="mu-caption flex items-center gap-2">
    <span
      aria-hidden="true"
      className={cn("size-1.5 shrink-0 rounded-full", active ? "bg-mu-primary motion-safe:animate-pulse" : "bg-mu-text-secondary/60")}
    />
    <span className={active ? "text-mu-text" : "text-mu-text-secondary"}>{label}</span>
  </li>
);

const AIInsights = () => {
  const t = useTranslate();
  const currentUser = useCurrentUser();
  const { data: tagCounts = {} } = useTagCounts(true);
  const [tab, setTab] = useState<InsightsTab>("insights");
  const [timeRange, setTimeRange] = useState<TimeRange>("month");
  const [tag, setTag] = useState("");
  const [customPrompt, setCustomPrompt] = useState("");
  const [generating, setGenerating] = useState(false);
  const [progress, setProgress] = useState<InsightsProgress | null>(null);
  const [elapsedSeconds, setElapsedSeconds] = useState(0);
  const [report, setReport] = useState<CachedInsightsReport | null>(null);
  const [question, setQuestion] = useState("");
  const [asking, setAsking] = useState(false);
  const [streamingAsk, setStreamingAsk] = useState<StreamingAsk | null>(null);
  const [history, setHistory] = useState<AskEntry[]>([]);
  const nextEntryId = useRef(0);
  const generateAbort = useRef<AbortController | null>(null);
  const askAbort = useRef<AbortController | null>(null);

  const cacheKey = `${INSIGHTS_CACHE_PREFIX}:${currentUser?.name ?? "guest"}:${timeRange}:${tag}`;

  useEffect(() => {
    setReport(readCachedReport(cacheKey));
  }, [cacheKey]);

  useEffect(() => {
    if (!generating) return;
    const startedAt = Date.now();
    setElapsedSeconds(0);
    const timer = window.setInterval(() => {
      setElapsedSeconds(Math.floor((Date.now() - startedAt) / 1000));
    }, 1000);
    return () => window.clearInterval(timer);
  }, [generating]);

  useEffect(() => {
    return () => {
      generateAbort.current?.abort();
      askAbort.current?.abort();
    };
  }, []);

  const timeRangeOptions = useMemo(
    () => [
      { value: "week", label: t("insights.time-range.week") },
      { value: "month", label: t("insights.time-range.month") },
      { value: "quarter", label: t("insights.time-range.quarter") },
      { value: "all", label: t("insights.time-range.all") },
    ],
    [t],
  );
  const tagOptions = useMemo(
    () => [
      { value: "", label: t("insights.tag.all") },
      ...Object.keys(tagCounts)
        .sort((left, right) => left.localeCompare(right))
        .map((value) => ({ value, label: `#${value}` })),
    ],
    [tagCounts, t],
  );

  const handleGenerate = async () => {
    if (generating) return;
    const controller = new AbortController();
    generateAbort.current = controller;
    setGenerating(true);
    setProgress({ stage: "loading", analyzedMemoCount: 0, receivedChars: 0 });
    const requestKey = cacheKey;
    const request = { timeRange, tag, customPrompt: customPrompt.trim() };
    try {
      const stream = aiServiceClient.streamGenerateInsights(request, { signal: controller.signal });
      let nextReport: CachedInsightsReport | null = null;
      for await (const event of stream) {
        if (controller.signal.aborted) break;
        switch (event.stage) {
          case "loading":
            setProgress({ stage: "loading", analyzedMemoCount: event.analyzedMemoCount, receivedChars: event.receivedChars });
            break;
          case "analyzing":
            setProgress({ stage: "analyzing", analyzedMemoCount: event.analyzedMemoCount, receivedChars: event.receivedChars });
            break;
          case "generating":
            setProgress({ stage: "generating", analyzedMemoCount: event.analyzedMemoCount, receivedChars: event.receivedChars });
            break;
          case "done":
            if (event.report) {
              nextReport = {
                overview: event.report.overview,
                topics: event.report.topics.map((topic) => ({
                  title: topic.title,
                  summary: topic.summary,
                  relatedMemoNames: [...topic.relatedMemoNames],
                })),
                reflectionQuestions: [...event.report.reflectionQuestions],
                analyzedMemoCount: event.report.analyzedMemoCount,
                referencedMemos: event.report.referencedMemos.map(toReferencedMemoMeta),
              };
            }
            break;
        }
      }
      if (nextReport) {
        writeCachedReport(requestKey, nextReport);
        setReport(nextReport);
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        handleError(error, showErrorToast, { context: t("insights.generate-error") });
      }
    } finally {
      if (generateAbort.current === controller) generateAbort.current = null;
      setGenerating(false);
      setProgress(null);
    }
  };

  const handleAsk = async () => {
    const text = question.trim();
    if (!text || asking) return;
    const controller = new AbortController();
    askAbort.current = controller;
    setAsking(true);
    setQuestion("");
    setStreamingAsk({ question: text, stage: "searching", matchedMemoCount: 0, answer: "" });
    let answer = "";
    let matchedMemoCount = 0;
    let referencedMemos: ReferencedMemoMeta[] = [];
    try {
      const stream = aiServiceClient.streamAskMemos({ question: text }, { signal: controller.signal });
      for await (const event of stream) {
        if (controller.signal.aborted) break;
        switch (event.stage) {
          case "searching":
            setStreamingAsk((previous) => previous && { ...previous, stage: "searching" });
            break;
          case "thinking":
            matchedMemoCount = event.matchedMemoCount;
            setStreamingAsk((previous) => previous && { ...previous, stage: "thinking", matchedMemoCount });
            break;
          case "answering":
            answer += event.delta;
            setStreamingAsk((previous) => previous && { ...previous, stage: "answering", matchedMemoCount, answer });
            break;
          case "done":
            if (event.matchedMemoCount > 0) matchedMemoCount = event.matchedMemoCount;
            referencedMemos = event.referencedMemos.map(toReferencedMemoMeta);
            break;
        }
      }
      if (answer.trim() !== "") {
        const entry: AskEntry = {
          id: nextEntryId.current++,
          question: text,
          answer: answer.trim(),
          referencedMemoNames: referencedMemos.map((memo) => memo.name),
          referencedMemos,
        };
        setHistory((previous) => [...previous, entry]);
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        handleError(error, showErrorToast, { context: t("insights.ask-error") });
      }
      if (answer.trim() !== "") {
        const entry: AskEntry = {
          id: nextEntryId.current++,
          question: text,
          answer: answer.trim(),
          referencedMemoNames: referencedMemos.map((memo) => memo.name),
          referencedMemos,
        };
        setHistory((previous) => [...previous, entry]);
      }
    } finally {
      if (askAbort.current === controller) askAbort.current = null;
      setStreamingAsk(null);
      setAsking(false);
    }
  };

  return (
    <section className="@container min-h-full w-full pb-10 pt-3 md:pt-6">
      <div className="mx-auto flex w-full max-w-4xl flex-col gap-5 px-4 sm:gap-6 sm:px-6">
        <header className="flex items-center gap-2 px-1">
          <SparklesIcon className="mu-icon size-5 text-mu-text-secondary" aria-hidden="true" />
          <h1 className="mu-heading text-mu-text">{t("insights.title")}</h1>
        </header>

        <Tabs.Root value={tab} onValueChange={(value) => setTab(value as InsightsTab)}>
          <Tabs.List aria-label={t("insights.tabs.label")}>
            <Tabs.Tab value="insights" icon={<SparklesIcon />}>
              {t("insights.tabs.insights")}
            </Tabs.Tab>
            <Tabs.Tab value="ask" icon={<MessageCircleIcon />}>
              {t("insights.tabs.ask")}
            </Tabs.Tab>
          </Tabs.List>

          <Tabs.Panel value="insights" tabIndex={-1} className="flex flex-col gap-4 pt-4">
            <div className="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
              <Field.Root>
                <Field.Label>{t("insights.time-range.label")}</Field.Label>
                <Select.Root
                  items={timeRangeOptions}
                  value={timeRange}
                  onValueChange={(value) => value !== null && setTimeRange(value as TimeRange)}
                >
                  <Select.Trigger>
                    <Select.Value />
                  </Select.Trigger>
                  <Select.Popup>
                    {timeRangeOptions.map((option) => (
                      <Select.Item key={option.value} value={option.value}>
                        {option.label}
                      </Select.Item>
                    ))}
                  </Select.Popup>
                </Select.Root>
              </Field.Root>
              <Field.Root>
                <Field.Label>{t("insights.tag.label")}</Field.Label>
                <Select.Root items={tagOptions} value={tag} onValueChange={(value) => value !== null && setTag(value)}>
                  <Select.Trigger>
                    <Select.Value />
                  </Select.Trigger>
                  <Select.Popup>
                    {tagOptions.map((option) => (
                      <Select.Item key={option.value || "all"} value={option.value}>
                        {option.label}
                      </Select.Item>
                    ))}
                  </Select.Popup>
                </Select.Root>
              </Field.Root>
              <Field.Root className="sm:col-span-2 lg:col-span-1">
                <Field.Label>{t("insights.focus.label")}</Field.Label>
                <Input
                  value={customPrompt}
                  maxLength={500}
                  placeholder={t("insights.focus.placeholder")}
                  onChange={(event) => setCustomPrompt(event.target.value)}
                />
              </Field.Root>
            </div>

            <div className="flex flex-wrap items-center gap-3">
              <Button
                variant="primary"
                onClick={() => void handleGenerate()}
                loading={generating}
                loadingLabel={t("insights.generating")}
                icon={<SparklesIcon />}
              >
                {t("insights.generate")}
              </Button>
              {report && (
                <span className="mu-caption text-mu-text-secondary">
                  {t("insights.analyzed-count", { count: report.analyzedMemoCount })}
                </span>
              )}
            </div>

            {generating && progress && (
              <section className="flex flex-col gap-3 rounded-mu-lg border border-mu-line bg-mu-surface p-4" aria-live="polite">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <div className="flex items-center gap-2">
                    <span aria-hidden="true" className="size-2 shrink-0 rounded-full bg-mu-primary motion-safe:animate-pulse" />
                    <span className="mu-label text-mu-text">{t("insights.progress.title")}</span>
                  </div>
                  <span className="mu-caption tabular-nums text-mu-text-secondary">
                    {t("insights.progress.elapsed", { seconds: elapsedSeconds })}
                  </span>
                </div>
                <ul className="flex flex-col gap-1.5">
                  <ProgressStep label={t("insights.progress.loading")} active={progress.stage === "loading"} />
                  {progress.stage !== "loading" && (
                    <ProgressStep
                      label={t("insights.progress.analyzing", { count: progress.analyzedMemoCount })}
                      active={progress.stage === "analyzing"}
                    />
                  )}
                  {progress.stage === "generating" && (
                    <ProgressStep label={t("insights.progress.generating", { count: progress.receivedChars })} active />
                  )}
                </ul>
                <div
                  role="progressbar"
                  aria-label={t("insights.progress.title")}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={insightsProgressPercent(progress)}
                  className="h-1.5 w-full overflow-hidden rounded-full bg-mu-well"
                >
                  <div
                    className="h-full rounded-full bg-mu-primary transition-[width] duration-300 motion-reduce:transition-none"
                    style={{ width: `${insightsProgressPercent(progress)}%` }}
                  />
                </div>
                <div className="flex justify-end">
                  <Button variant="neutral" size="sm" icon={<SquareIcon />} onClick={() => generateAbort.current?.abort()}>
                    {t("common.cancel")}
                  </Button>
                </div>
              </section>
            )}

            {report ? (
              <div className="flex flex-col gap-4">
                <section className="flex flex-col gap-2 rounded-mu-lg border border-mu-line bg-mu-surface p-4">
                  <h2 className="mu-label text-mu-text">{t("insights.overview")}</h2>
                  <p className="mu-body whitespace-pre-wrap text-mu-text">{report.overview}</p>
                </section>

                {report.topics.length > 0 && (
                  <section className="flex flex-col gap-3">
                    <h2 className="mu-label text-mu-text">{t("insights.topics")}</h2>
                    <div className="grid gap-3 md:grid-cols-2">
                      {report.topics.map((topic, index) => (
                        <article
                          key={`${topic.title}-${index}`}
                          className="flex flex-col gap-2 rounded-mu-lg border border-mu-line bg-mu-surface p-4"
                        >
                          <h3 className="mu-title text-mu-text">{topic.title}</h3>
                          <p className="mu-body text-mu-text-secondary">{topic.summary}</p>
                          <MemoLinks names={topic.relatedMemoNames} referencedMemos={report.referencedMemos} />
                        </article>
                      ))}
                    </div>
                  </section>
                )}

                {report.reflectionQuestions.length > 0 && (
                  <section className="flex flex-col gap-2">
                    <h2 className="mu-label text-mu-text">{t("insights.reflection")}</h2>
                    <ul className="flex flex-col gap-2">
                      {report.reflectionQuestions.map((reflectionQuestion, index) => (
                        <li
                          key={`${reflectionQuestion}-${index}`}
                          className="flex flex-wrap items-center justify-between gap-3 rounded-mu-lg border border-mu-line bg-mu-surface p-3"
                        >
                          <p className="mu-body min-w-0 flex-1 text-mu-text">{reflectionQuestion}</p>
                          <Button
                            variant="ghost"
                            size="sm"
                            className="shrink-0"
                            onClick={() => {
                              setQuestion(reflectionQuestion);
                              setTab("ask");
                            }}
                          >
                            {t("insights.ask-this")}
                          </Button>
                        </li>
                      ))}
                    </ul>
                  </section>
                )}
              </div>
            ) : (
              !generating && (
                <div className="rounded-mu-lg border border-dashed border-mu-line p-6 text-center mu-body text-mu-text-secondary">
                  {t("insights.empty")}
                </div>
              )
            )}
          </Tabs.Panel>

          <Tabs.Panel value="ask" tabIndex={-1} className="flex flex-col gap-4 pt-4">
            <div className="flex flex-wrap gap-2">
              {STARTER_KEYS.map((key) => (
                <Button key={key} variant="neutral" size="sm" shape="pill" onClick={() => setQuestion(t(key))}>
                  {t(key)}
                </Button>
              ))}
            </div>

            <form
              className="flex flex-col gap-2 sm:flex-row sm:items-end"
              onSubmit={(event) => {
                event.preventDefault();
                void handleAsk();
              }}
            >
              <Field.Root className="min-w-0 flex-1">
                <Field.Label>{t("insights.ask.question-label")}</Field.Label>
                <Input
                  value={question}
                  maxLength={2000}
                  placeholder={t("insights.ask.placeholder")}
                  onChange={(event) => setQuestion(event.target.value)}
                />
              </Field.Root>
              <Button
                type="submit"
                variant="primary"
                loading={asking}
                loadingLabel={t("insights.ask.asking")}
                disabled={question.trim() === ""}
                icon={<MessageCircleIcon />}
              >
                {t("insights.ask.submit")}
              </Button>
            </form>

            {history.length === 0 && !streamingAsk ? (
              <div className="rounded-mu-lg border border-dashed border-mu-line p-6 text-center mu-body text-mu-text-secondary">
                {t("insights.ask.empty")}
              </div>
            ) : (
              <div className="flex flex-col gap-4">
                {history.map((entry) => (
                  <article key={entry.id} className="flex flex-col gap-3 rounded-mu-lg border border-mu-line bg-mu-surface p-4">
                    <div className="flex flex-col gap-1">
                      <span className="mu-caption text-mu-text-secondary">{t("insights.ask.you")}</span>
                      <p className="mu-body whitespace-pre-wrap text-mu-text">{entry.question}</p>
                    </div>
                    <div className="flex flex-col gap-2">
                      <span className="mu-caption text-mu-text-secondary">{t("insights.ask.ai")}</span>
                      <MemoContentView content={entry.answer} attachments={[]} />
                      <MemoLinks
                        names={entry.referencedMemoNames}
                        referencedMemos={entry.referencedMemos}
                        label={t("insights.ask.referenced")}
                      />
                    </div>
                  </article>
                ))}

                {streamingAsk && (
                  <article className="flex flex-col gap-3 rounded-mu-lg border border-mu-line bg-mu-surface p-4">
                    <div className="flex flex-col gap-1">
                      <span className="mu-caption text-mu-text-secondary">{t("insights.ask.you")}</span>
                      <p className="mu-body whitespace-pre-wrap text-mu-text">{streamingAsk.question}</p>
                    </div>
                    <div className="flex flex-col gap-2">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <span className="mu-caption text-mu-text-secondary">{t("insights.ask.ai")}</span>
                        <Button variant="neutral" size="sm" icon={<SquareIcon />} onClick={() => askAbort.current?.abort()}>
                          {t("insights.ask.stop")}
                        </Button>
                      </div>
                      <div className="flex items-center gap-2 mu-caption text-mu-text-secondary" aria-live="polite">
                        <span aria-hidden="true" className="size-2 shrink-0 rounded-full bg-mu-primary motion-safe:animate-pulse" />
                        <span>
                          {streamingAsk.stage === "searching"
                            ? t("insights.ask.status-searching")
                            : streamingAsk.stage === "thinking"
                              ? t("insights.ask.status-thinking", { count: streamingAsk.matchedMemoCount })
                              : t("insights.ask.status-answering")}
                        </span>
                      </div>
                      {streamingAsk.answer && <MemoContentView content={streamingAsk.answer} attachments={[]} />}
                    </div>
                  </article>
                )}
              </div>
            )}
          </Tabs.Panel>
        </Tabs.Root>
      </div>
    </section>
  );
};

export default AIInsights;
