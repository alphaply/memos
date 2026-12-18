import { badgeClasses } from "@usememos/ui";
import { HashIcon } from "lucide-react";
import { Link } from "react-router-dom";
import { extractMemoIdFromName } from "@/lib/resource-names";
import { cn } from "@/lib/utils";

/** Display metadata for a memo cited by an AI answer. */
export interface ReferencedMemoMeta {
  name: string;
  snippet: string;
  createTime: string;
}

export const toReferencedMemoMeta = (memo: ReferencedMemoMeta): ReferencedMemoMeta => ({
  name: memo.name,
  snippet: memo.snippet,
  createTime: memo.createTime,
});

export const parseReferencedMemos = (value: unknown): ReferencedMemoMeta[] => {
  if (!Array.isArray(value)) return [];
  return value.flatMap((item) => {
    if (!item || typeof item !== "object") return [];
    const memo = item as Partial<ReferencedMemoMeta>;
    if (typeof memo.name !== "string" || typeof memo.snippet !== "string" || typeof memo.createTime !== "string") return [];
    return [{ name: memo.name, snippet: memo.snippet, createTime: memo.createTime }];
  });
};

const chipClasses = cn(badgeClasses({ tone: "neutral", size: "sm" }), "transition-colors hover:bg-mu-hover");

/** A readable chip for a cited memo: MM-DD · snippet, or a short UID when metadata is missing. */
export const ReferencedMemoChip = ({ name, meta }: { name: string; meta?: ReferencedMemoMeta }) => {
  const uid = extractMemoIdFromName(name);
  if (!meta) {
    return (
      <Link to={`/memos/${uid}`} title={name} className={chipClasses}>
        <HashIcon aria-hidden="true" className="mu-icon-xs shrink-0" />
        <span className="max-w-32 truncate">{uid.slice(0, 8)}</span>
      </Link>
    );
  }
  const shortDate = meta.createTime.length >= 10 ? meta.createTime.slice(5, 10) : meta.createTime;
  const snippet = meta.snippet.trim();
  const label = snippet ? `${shortDate} · ${snippet}` : shortDate;
  const title = snippet ? `${meta.createTime} · ${snippet}` : meta.createTime;
  return (
    <Link to={`/memos/${uid}`} title={title} className={chipClasses}>
      <span className="max-w-56 truncate">{label}</span>
    </Link>
  );
};
