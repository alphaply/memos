import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Badge, Button, buttonClasses, Field, Select, Skeleton, Tabs } from "@usememos/ui";
import { ChevronLeftIcon, ChevronRightIcon, CompassIcon, HashIcon, PinIcon, RefreshCwIcon, SparklesIcon, SquareIcon } from "lucide-react";
import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { Link } from "react-router-dom";
import ClampedSection from "@/components/ClampedSection";
import { MemoContentView } from "@/components/MemoEditor/view/MemoContentView";
import { ReferencedMemoChip, type ReferencedMemoMeta, toReferencedMemoMeta } from "@/components/ReferencedMemoChip";
import { aiServiceClient } from "@/connect";
import useCurrentUser from "@/hooks/useCurrentUser";
import { useReviewMemos } from "@/hooks/useMemoQueries";
import { useTagCounts } from "@/hooks/useUserQueries";
import i18n from "@/i18n";
import { handleError } from "@/lib/error";
import { extractMemoIdFromName } from "@/lib/resource-names";
import { showErrorToast } from "@/lib/toast";
import type { Memo } from "@/types/proto/api/memo_service_pb";
import { useTranslate } from "@/utils/i18n";

type ReviewTab = "review" | "walk";

const DAILY_REVIEW_COUNT = 5;
const REFLECT_CONTENT_LIMIT = 1500;

interface DailyReviewItem {
  memo: Memo;
  onThisDay: boolean;
}

interface ReflectionState {
  memoName: string;
  answer: string;
  stage: "searching" | "thinking" | "answering" | "done";
  matchedMemoCount: number;
  referencedMemos: ReferencedMemoMeta[];
}

const hashString = (value: string): number => {
  let hash = 2166136261;
  for (let index = 0; index < value.length; index++) {
    hash ^= value.charCodeAt(index);
    hash = Math.imul(hash, 16777619);
  }
  return hash >>> 0;
};

const createSeededRandom = (seed: string) => {
  let state = hashString(seed);
  return () => {
    state += 0x6d2b79f5;
    let value = state;
    value = Math.imul(value ^ (value >>> 15), value | 1);
    value ^= value + Math.imul(value ^ (value >>> 7), value | 61);
    return ((value ^ (value >>> 14)) >>> 0) / 4294967296;
  };
};

const shuffleWithSeed = <T,>(items: T[], seed: string): T[] => {
  const shuffled = [...items];
  const random = createSeededRandom(seed);
  for (let index = shuffled.length - 1; index > 0; index--) {
    const swapIndex = Math.floor(random() * (index + 1));
    [shuffled[index], shuffled[swapIndex]] = [shuffled[swapIndex], shuffled[index]];
  }
  return shuffled;
};

const getLocalDateKey = (date: Date): string =>
  `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, "0")}-${String(date.getDate()).padStart(2, "0")}`;

/** Up to five memos for today: on-this-day memories first, then a seeded random pick of older memos. */
const buildDailyReview = (memos: Memo[], dateKey: string, batch: number): DailyReviewItem[] => {
  const [year = 0, month = 1, day = 1] = dateKey.split("-").map((part) => Number.parseInt(part, 10));
  const todayStart = new Date(year, month - 1, day).getTime();

  const onThisDay = memos
    .filter((memo) => {
      if (!memo.createTime) return false;
      const created = timestampDate(memo.createTime);
      return created.getFullYear() < year && created.getMonth() === month - 1 && created.getDate() === day;
    })
    .sort((left, right) => {
      const leftTime = left.createTime ? timestampDate(left.createTime).getTime() : 0;
      const rightTime = right.createTime ? timestampDate(right.createTime).getTime() : 0;
      return rightTime - leftTime;
    });

  const selected: DailyReviewItem[] = onThisDay.slice(0, DAILY_REVIEW_COUNT).map((memo) => ({ memo, onThisDay: true }));
  const chosen = new Set(selected.map((item) => item.memo.name));

  const older = memos.filter((memo) => {
    if (chosen.has(memo.name) || !memo.createTime) return false;
    return timestampDate(memo.createTime).getTime() < todayStart;
  });
  const pool = older.length > 0 ? older : memos.filter((memo) => !chosen.has(memo.name));
  for (const memo of shuffleWithSeed(pool, `${dateKey}:${batch}`)) {
    if (selected.length >= DAILY_REVIEW_COUNT) break;
    if (chosen.has(memo.name)) continue;
    chosen.add(memo.name);
    selected.push({ memo, onThisDay: false });
  }
  return selected;
};

const pickRandomMemo = (pool: Memo[], excludeName?: string): Memo | undefined => {
  if (pool.length === 0) return undefined;
  const candidates = excludeName && pool.length > 1 ? pool.filter((memo) => memo.name !== excludeName) : pool;
  return candidates[Math.floor(Math.random() * candidates.length)];
};

const ReviewMemoCard = ({ memo, badge }: { memo: Memo; badge?: string }) => {
  const t = useTranslate();
  const createdDate = memo.createTime ? timestampDate(memo.createTime) : undefined;

  return (
    <article className="flex flex-col gap-3 rounded-mu-lg border border-mu-line bg-mu-surface p-4">
      <div className="flex flex-wrap items-center gap-2 mu-caption text-mu-text-secondary">
        {createdDate && (
          <time dateTime={createdDate.toISOString()}>
            {createdDate.toLocaleDateString(i18n.language, { year: "numeric", month: "long", day: "numeric" })}
          </time>
        )}
        {badge && (
          <Badge tone="primary" size="xs">
            {badge}
          </Badge>
        )}
        {memo.pinned && <PinIcon aria-hidden="true" className="mu-icon-xs" />}
      </div>
      <ClampedSection enabled>
        <MemoContentView content={memo.content} attachments={memo.attachments} memoName={memo.name} compact />
      </ClampedSection>
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap gap-1.5">
          {memo.tags.map((tag) => (
            <Badge key={tag} tone="neutral" size="sm" icon={<HashIcon />}>
              {tag}
            </Badge>
          ))}
        </div>
        <Link to={`/memos/${extractMemoIdFromName(memo.name)}`} className={buttonClasses({ variant: "ghost", size: "sm" })}>
          {t("review.open-memo")}
        </Link>
      </div>
    </article>
  );
};

const Review = () => {
  const t = useTranslate();
  const currentUser = useCurrentUser();
  const { data: memos = [], isLoading, isError, refetch } = useReviewMemos(currentUser?.name);
  const { data: tagCounts = {} } = useTagCounts(true);
  const [tab, setTab] = useState<ReviewTab>("review");
  const [batch, setBatch] = useState(0);
  const [dateKey] = useState(() => getLocalDateKey(new Date()));
  const [walkTag, setWalkTag] = useState("");
  const [walk, setWalk] = useState<{ history: string[]; position: number }>({ history: [], position: -1 });
  const [reflection, setReflection] = useState<ReflectionState | null>(null);
  const [reflecting, setReflecting] = useState(false);
  const reflectAbort = useRef<AbortController | null>(null);

  const dailyMemos = useMemo(() => buildDailyReview(memos, dateKey, batch), [memos, dateKey, batch]);
  const walkMemos = useMemo(() => (walkTag ? memos.filter((memo) => memo.tags.includes(walkTag)) : memos), [memos, walkTag]);
  const memoByName = useMemo(() => new Map(memos.map((memo) => [memo.name, memo])), [memos]);
  const currentWalkName = walk.position >= 0 ? walk.history[walk.position] : undefined;
  const currentWalkMemo = currentWalkName ? memoByName.get(currentWalkName) : undefined;
  const canGoPrevious = walk.position > 0;

  useEffect(() => {
    if (walkMemos.length === 0) {
      setWalk({ history: [], position: -1 });
      return;
    }
    setWalk((previous) => {
      const previousName = previous.position >= 0 ? previous.history[previous.position] : undefined;
      if (previousName && walkMemos.some((memo) => memo.name === previousName)) {
        return previous;
      }
      const first = walkMemos[Math.floor(Math.random() * walkMemos.length)];
      return { history: [first.name], position: 0 };
    });
  }, [walkMemos]);

  const cancelReflection = useCallback(() => {
    reflectAbort.current?.abort();
    reflectAbort.current = null;
    setReflecting(false);
    setReflection(null);
  }, []);

  useEffect(() => {
    return () => reflectAbort.current?.abort();
  }, []);

  const goToPrevious = useCallback(() => {
    cancelReflection();
    setWalk((previous) => (previous.position > 0 ? { ...previous, position: previous.position - 1 } : previous));
  }, [cancelReflection]);

  const goToNextRandom = useCallback(() => {
    if (walkMemos.length === 0) return;
    cancelReflection();
    setWalk((previous) => {
      const currentName = previous.position >= 0 ? previous.history[previous.position] : undefined;
      const next = pickRandomMemo(walkMemos, currentName);
      if (!next) return previous;
      return {
        history: [...previous.history.slice(0, previous.position + 1), next.name],
        position: previous.position + 1,
      };
    });
  }, [walkMemos, cancelReflection]);

  useEffect(() => {
    if (tab !== "walk") return;
    const handleKeyDown = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target;
      if (target instanceof HTMLElement) {
        const tagName = target.tagName;
        if (tagName === "INPUT" || tagName === "TEXTAREA" || tagName === "SELECT" || target.isContentEditable) return;
      }
      if (event.key === "ArrowLeft") {
        if (!canGoPrevious) return;
        event.preventDefault();
        goToPrevious();
      } else if (event.key === "ArrowRight") {
        event.preventDefault();
        goToNextRandom();
      }
    };
    window.addEventListener("keydown", handleKeyDown);
    return () => window.removeEventListener("keydown", handleKeyDown);
  }, [canGoPrevious, goToNextRandom, goToPrevious, tab]);

  const walkTagOptions = useMemo(
    () => [
      { value: "", label: t("review.walk.all-tags") },
      ...Object.keys(tagCounts)
        .sort((left, right) => left.localeCompare(right))
        .map((value) => ({ value, label: `#${value}` })),
    ],
    [tagCounts, t],
  );

  const handleWalkTagChange = (value: string) => {
    setWalkTag(value);
    setWalk({ history: [], position: -1 });
    cancelReflection();
  };

  const handleReflect = async () => {
    if (!currentWalkMemo || reflecting) return;
    const controller = new AbortController();
    reflectAbort.current = controller;
    const memoName = currentWalkMemo.name;
    setReflecting(true);
    setReflection({ memoName, answer: "", stage: "searching", matchedMemoCount: 0, referencedMemos: [] });
    let answer = "";
    try {
      const content = Array.from(currentWalkMemo.content).slice(0, REFLECT_CONTENT_LIMIT).join("");
      const question = t("review.reflect-prompt", { content });
      const stream = aiServiceClient.streamAskMemos({ question }, { signal: controller.signal });
      for await (const event of stream) {
        if (controller.signal.aborted) break;
        switch (event.stage) {
          case "searching":
            setReflection((previous) => (previous && previous.memoName === memoName ? { ...previous, stage: "searching" } : previous));
            break;
          case "thinking":
            setReflection((previous) =>
              previous && previous.memoName === memoName
                ? { ...previous, stage: "thinking", matchedMemoCount: event.matchedMemoCount }
                : previous,
            );
            break;
          case "answering":
            answer += event.delta;
            setReflection((previous) =>
              previous && previous.memoName === memoName ? { ...previous, stage: "answering", answer } : previous,
            );
            break;
          case "done":
            setReflection((previous) =>
              previous && previous.memoName === memoName
                ? {
                    ...previous,
                    stage: "done",
                    matchedMemoCount: event.matchedMemoCount,
                    referencedMemos: event.referencedMemos.map(toReferencedMemoMeta),
                  }
                : previous,
            );
            break;
        }
      }
    } catch (error) {
      if (!controller.signal.aborted) {
        handleError(error, showErrorToast, { context: t("review.reflect-error") });
      }
    } finally {
      if (reflectAbort.current === controller) {
        reflectAbort.current = null;
        setReflecting(false);
        if (answer.trim() === "") {
          setReflection((previous) => (previous && previous.memoName === memoName ? null : previous));
        }
      }
    }
  };

  const renderMemoState = (content: ReactNode) => {
    if (isLoading) {
      return (
        <div className="flex flex-col gap-3">
          <Skeleton className="h-28 w-full rounded-mu-lg" />
          <Skeleton className="h-28 w-full rounded-mu-lg" />
        </div>
      );
    }
    if (isError) {
      return (
        <div className="flex flex-col items-center gap-3 rounded-mu-lg border border-mu-line p-6 text-center">
          <p className="mu-body text-mu-text-secondary">{t("review.load-error")}</p>
          <Button variant="neutral" size="sm" onClick={() => void refetch()}>
            {t("common.retry")}
          </Button>
        </div>
      );
    }
    return content;
  };

  return (
    <section className="@container min-h-full w-full pb-10 pt-3 md:pt-6">
      <div className="mx-auto flex w-full max-w-3xl flex-col gap-5 px-4 sm:gap-6 sm:px-6">
        <header className="flex items-center gap-2 px-1">
          <CompassIcon className="mu-icon size-5 text-mu-text-secondary" aria-hidden="true" />
          <h1 className="mu-heading text-mu-text">{t("review.title")}</h1>
        </header>

        <Tabs.Root value={tab} onValueChange={(value) => setTab(value as ReviewTab)}>
          <Tabs.List aria-label={t("review.tabs.label")}>
            <Tabs.Tab value="review" icon={<RefreshCwIcon />}>
              {t("review.tabs.review")}
            </Tabs.Tab>
            <Tabs.Tab value="walk" icon={<CompassIcon />}>
              {t("review.tabs.walk")}
            </Tabs.Tab>
          </Tabs.List>

          <Tabs.Panel value="review" tabIndex={-1} className="flex flex-col gap-4 pt-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
              <p className="mu-body text-mu-text-secondary">{t("review.review-description")}</p>
              <Button variant="neutral" size="sm" icon={<RefreshCwIcon />} onClick={() => setBatch((value) => value + 1)}>
                {t("review.refresh")}
              </Button>
            </div>
            {renderMemoState(
              dailyMemos.length === 0 ? (
                <div className="rounded-mu-lg border border-dashed border-mu-line p-6 text-center mu-body text-mu-text-secondary">
                  {t("review.empty")}
                </div>
              ) : (
                <div className="flex flex-col gap-3">
                  {dailyMemos.map(({ memo, onThisDay }) => (
                    <ReviewMemoCard key={memo.name} memo={memo} badge={onThisDay ? t("review.on-this-day") : undefined} />
                  ))}
                </div>
              ),
            )}
          </Tabs.Panel>

          <Tabs.Panel value="walk" tabIndex={-1} className="flex flex-col gap-4 pt-4">
            <Field.Root className="w-48">
              <Field.Label>{t("review.walk.tag-label")}</Field.Label>
              <Select.Root items={walkTagOptions} value={walkTag} onValueChange={(value) => value !== null && handleWalkTagChange(value)}>
                <Select.Trigger>
                  <Select.Value />
                </Select.Trigger>
                <Select.Popup>
                  {walkTagOptions.map((option) => (
                    <Select.Item key={option.value || "all"} value={option.value}>
                      {option.label}
                    </Select.Item>
                  ))}
                </Select.Popup>
              </Select.Root>
            </Field.Root>

            {renderMemoState(
              !currentWalkMemo ? (
                <div className="rounded-mu-lg border border-dashed border-mu-line p-6 text-center mu-body text-mu-text-secondary">
                  {t("review.walk.empty")}
                </div>
              ) : (
                <div className="flex flex-col gap-4">
                  <ReviewMemoCard memo={currentWalkMemo} />
                  <div className="flex flex-wrap items-center justify-between gap-2">
                    <div className="flex items-center gap-2">
                      <Button variant="neutral" size="sm" icon={<ChevronLeftIcon />} disabled={!canGoPrevious} onClick={goToPrevious}>
                        {t("review.walk.previous")}
                      </Button>
                      <Button
                        variant="neutral"
                        size="sm"
                        iconEnd={<ChevronRightIcon />}
                        disabled={walkMemos.length === 0}
                        onClick={goToNextRandom}
                      >
                        {t("review.walk.next")}
                      </Button>
                    </div>
                    <div className="flex items-center gap-2">
                      <Button
                        variant="neutral"
                        size="sm"
                        icon={<SparklesIcon />}
                        loading={reflecting}
                        loadingLabel={t("review.walk.reflecting")}
                        onClick={() => void handleReflect()}
                      >
                        {t("review.walk.reflect")}
                      </Button>
                      <Link
                        to={`/memos/${extractMemoIdFromName(currentWalkMemo.name)}`}
                        className={buttonClasses({ variant: "ghost", size: "sm" })}
                      >
                        {t("review.open-memo")}
                      </Link>
                    </div>
                  </div>
                  <p className="mu-caption text-mu-text-secondary">{t("review.walk.hint")}</p>
                  {reflection && reflection.memoName === currentWalkMemo.name && (
                    <section className="flex flex-col gap-2 rounded-mu-lg border border-mu-line bg-mu-surface p-4">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <h2 className="mu-label text-mu-text">{t("review.walk.reflection-title")}</h2>
                        {reflecting && (
                          <Button variant="neutral" size="sm" icon={<SquareIcon />} onClick={() => reflectAbort.current?.abort()}>
                            {t("review.walk.reflect-stop")}
                          </Button>
                        )}
                      </div>
                      {reflecting && (
                        <div className="flex items-center gap-2 mu-caption text-mu-text-secondary" aria-live="polite">
                          <span aria-hidden="true" className="size-2 shrink-0 rounded-full bg-mu-primary motion-safe:animate-pulse" />
                          <span>
                            {reflection.stage === "searching"
                              ? t("review.walk.reflect-searching")
                              : reflection.stage === "thinking"
                                ? t("review.walk.reflect-thinking", { count: reflection.matchedMemoCount })
                                : reflection.stage === "answering"
                                  ? t("review.walk.reflect-answering")
                                  : t("review.walk.reflect-answering")}
                          </span>
                        </div>
                      )}
                      {reflection.answer && <MemoContentView content={reflection.answer} attachments={[]} />}
                      {reflection.referencedMemos.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="mu-caption text-mu-text-secondary">{t("review.walk.reflect-referenced")}</span>
                          {reflection.referencedMemos.map((memo) => (
                            <ReferencedMemoChip key={memo.name} name={memo.name} meta={memo} />
                          ))}
                        </div>
                      )}
                    </section>
                  )}
                </div>
              ),
            )}
          </Tabs.Panel>
        </Tabs.Root>
      </div>
    </section>
  );
};

export default Review;
