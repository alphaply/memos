import { Button, Field, Input, Select, Tabs, badgeClasses } from "@usememos/ui";
import { HashIcon, MessageCircleIcon, SparklesIcon } from "lucide-react";
import { useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { MemoContentView } from "@/components/MemoEditor/view/MemoContentView";
import { aiServiceClient } from "@/connect";
import useCurrentUser from "@/hooks/useCurrentUser";
import { useTagCounts } from "@/hooks/useUserQueries";
import { handleError } from "@/lib/error";
import { extractMemoIdFromName } from "@/lib/resource-names";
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
}

interface AskEntry {
  id: number;
  question: string;
  answer: string;
  referencedMemoNames: string[];
}

const INSIGHTS_CACHE_PREFIX = "memos-ai-insights-report";

const STARTER_KEYS = [
  "insights.ask.starters.recent",
  "insights.ask.starters.takeaways",
  "insights.ask.starters.actions",
] as const;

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

const MemoLink = ({ name }: { name: string }) => {
  const uid = extractMemoIdFromName(name);
  return (
    <Link
      to={`/memos/${uid}`}
      title={name}
      className={cn(badgeClasses({ tone: "neutral", size: "sm" }), "transition-colors hover:bg-mu-hover")}
    >
      <HashIcon aria-hidden="true" className="mu-icon-xs shrink-0" />
      <span className="max-w-32 truncate">{uid.slice(0, 8)}</span>
    </Link>
  );
};

const MemoLinks = ({ names }: { names: string[] }) => {
  const t = useTranslate();
  if (names.length === 0) return null;
  return (
    <div className="flex flex-wrap items-center gap-1.5">
      <span className="mu-caption text-mu-text-secondary">{t("insights.related-memos")}</span>
      {names.map((name) => (
        <MemoLink key={name} name={name} />
      ))}
    </div>
  );
};

const AIInsights = () => {
  const t = useTranslate();
  const currentUser = useCurrentUser();
  const { data: tagCounts = {} } = useTagCounts(true);
  const [tab, setTab] = useState<InsightsTab>("insights");
  const [timeRange, setTimeRange] = useState<TimeRange>("month");
  const [tag, setTag] = useState("");
  const [customPrompt, setCustomPrompt] = useState("");
  const [generating, setGenerating] = useState(false);
  const [report, setReport] = useState<CachedInsightsReport | null>(null);
  const [question, setQuestion] = useState("");
  const [asking, setAsking] = useState(false);
  const [history, setHistory] = useState<AskEntry[]>([]);
  const nextEntryId = useRef(0);

  const cacheKey = `${INSIGHTS_CACHE_PREFIX}:${currentUser?.name ?? "guest"}:${timeRange}:${tag}`;

  useEffect(() => {
    setReport(readCachedReport(cacheKey));
  }, [cacheKey]);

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
    setGenerating(true);
    const requestKey = cacheKey;
    try {
      const response = await aiServiceClient.generateInsights({ timeRange, tag, customPrompt: customPrompt.trim() });
      const nextReport: CachedInsightsReport = {
        overview: response.overview,
        topics: response.topics.map((topic) => ({
          title: topic.title,
          summary: topic.summary,
          relatedMemoNames: [...topic.relatedMemoNames],
        })),
        reflectionQuestions: [...response.reflectionQuestions],
        analyzedMemoCount: response.analyzedMemoCount,
      };
      writeCachedReport(requestKey, nextReport);
      setReport(nextReport);
    } catch (error) {
      handleError(error, showErrorToast, { context: t("insights.generate-error") });
    } finally {
      setGenerating(false);
    }
  };

  const handleAsk = async () => {
    const text = question.trim();
    if (!text || asking) return;
    setAsking(true);
    try {
      const response = await aiServiceClient.askMemos({ question: text });
      const entry: AskEntry = {
        id: nextEntryId.current++,
        question: text,
        answer: response.answer,
        referencedMemoNames: [...response.referencedMemoNames],
      };
      setHistory((previous) => [...previous, entry]);
      setQuestion("");
    } catch (error) {
      handleError(error, showErrorToast, { context: t("insights.ask-error") });
    } finally {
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
                          <MemoLinks names={topic.relatedMemoNames} />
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
              <div className="rounded-mu-lg border border-dashed border-mu-line p-6 text-center mu-body text-mu-text-secondary">
                {t("insights.empty")}
              </div>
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

            {history.length === 0 ? (
              <div className="rounded-mu-lg border border-dashed border-mu-line p-6 text-center mu-body text-mu-text-secondary">
                {t("insights.ask.empty")}
              </div>
            ) : (
              <div className="flex flex-col gap-4">
                {history.map((entry) => (
                  <article
                    key={entry.id}
                    className="flex flex-col gap-3 rounded-mu-lg border border-mu-line bg-mu-surface p-4"
                  >
                    <div className="flex flex-col gap-1">
                      <span className="mu-caption text-mu-text-secondary">{t("insights.ask.you")}</span>
                      <p className="mu-body whitespace-pre-wrap text-mu-text">{entry.question}</p>
                    </div>
                    <div className="flex flex-col gap-2">
                      <span className="mu-caption text-mu-text-secondary">{t("insights.ask.ai")}</span>
                      <MemoContentView content={entry.answer} attachments={[]} />
                      {entry.referencedMemoNames.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="mu-caption text-mu-text-secondary">{t("insights.ask.referenced")}</span>
                          {entry.referencedMemoNames.map((name) => (
                            <MemoLink key={name} name={name} />
                          ))}
                        </div>
                      )}
                    </div>
                  </article>
                ))}
              </div>
            )}
          </Tabs.Panel>
        </Tabs.Root>
      </div>
    </section>
  );
};

export default AIInsights;
