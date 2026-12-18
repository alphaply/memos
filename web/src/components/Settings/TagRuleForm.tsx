import { Badge, Button, Combobox, Field, Input } from "@usememos/ui";
import { CheckIcon, PaletteIcon, SlashIcon, SparklesIcon, XIcon } from "lucide-react";
import { useId, useMemo, useState } from "react";
import { aiServiceClient } from "@/connect";
import { colorToHex, hexToColor } from "@/lib/color";
import { getErrorMessage } from "@/lib/error";
import { type TagRulePatch, tagBlurKey, tagBlurSource, tagColorKey, tagRuleLabel } from "@/lib/tag";
import { showErrorToast } from "@/lib/toast";
import type { UserSetting_TagMetadata } from "@/types/proto/api/user_service_pb";
import { useTranslate } from "@/utils/i18n";

const colors = {
  red: "#dc5052",
  orange: "#ed9228",
  green: "#50a453",
  teal: "#1baba2",
  blue: "#448bed",
  violet: "#9461dc",
} as const;

interface Props {
  mode: "blur" | "color";
  editing?: string;
  tags: Record<string, UserSetting_TagMetadata>;
  names: string[];
  saving: boolean;
  onSave: (key: string, patch: TagRulePatch) => void;
  onCancel: () => void;
}

function ColorPicker({
  label,
  emoji,
  color,
  setColor,
  saving,
}: {
  label: string;
  emoji?: string;
  color?: string;
  setColor: (color?: string) => void;
  saving: boolean;
}) {
  const t = useTranslate();
  const id = useId();
  return (
    <div className="flex min-w-0 flex-col gap-2">
      <div className="flex min-w-0 flex-wrap items-center gap-2">
        <span id={id} className="mu-label text-mu-text">
          {t("setting.tags.background-color")}
        </span>
        {label && (
          <Badge color={color} className="min-w-0 max-w-full" title={label}>
            {emoji && <span className="shrink-0">{emoji}</span>}
            <span className="truncate">{label}</span>
          </Badge>
        )}
      </div>
      <div role="group" aria-labelledby={id} className="flex flex-wrap items-center gap-0.5">
        <Button
          variant="ghost"
          size="md"
          type="button"
          aria-pressed={!color}
          disabled={saving}
          className="aria-pressed:bg-mu-hover"
          icon={<SlashIcon />}
          onClick={() => setColor(undefined)}
        >
          {t("setting.tags.default-color")}
        </Button>
        {(Object.keys(colors) as (keyof typeof colors)[]).map((key) => {
          const value = colors[key];
          return (
            <Button
              key={key}
              variant="ghost"
              size="md"
              type="button"
              aria-pressed={value === color}
              aria-label={t(`editor.drawing.color-${key}`)}
              disabled={saving}
              icon={
                <span className="flex size-6 items-center justify-center rounded-full" style={{ backgroundColor: value }}>
                  {value === color && <CheckIcon className="text-white" />}
                </span>
              }
              onClick={() => setColor(value)}
            />
          );
        })}
        <label className="relative flex size-8 items-center justify-center rounded-mu-md border border-transparent text-mu-text-secondary hover:bg-mu-hover has-[:focus-visible]:border-mu-focus">
          <PaletteIcon className="mu-icon" />
          <input
            type="color"
            className="absolute inset-0 size-full cursor-pointer opacity-0"
            disabled={saving}
            value={color ?? colors.blue}
            onChange={(event) => setColor(event.target.value)}
            aria-label={t("setting.tags.background-color")}
          />
        </label>
      </div>
    </div>
  );
}

export default function TagRuleForm({ mode, editing, tags, names, saving, onSave, onCancel }: Props) {
  const t = useTranslate();
  const blur = mode === "blur";
  const original = editing ? colorToHex(tags[editing]?.backgroundColor) : undefined;
  const originalEmoji = editing ? (tags[editing]?.emoji ?? "") : "";
  const [input, setInput] = useState("");
  const [open, setOpen] = useState(false);
  const [color, setColor] = useState(original);
  const [emoji, setEmoji] = useState(originalEmoji);
  const [suggesting, setSuggesting] = useState(false);
  const name = input.trim().replace(/^#/, "");
  const ruleKey = blur ? tagBlurKey : tagColorKey;
  const key = editing ?? ruleKey(name);
  const label = key ? tagRuleLabel(key) : "";
  const trimmedEmoji = emoji.trim();
  const source = blur && name ? tagBlurSource(name, tags) : undefined;
  const hasRule = (meta?: UserSetting_TagMetadata) => (blur ? !!meta?.blurContent : !!(meta?.backgroundColor || meta?.emoji));
  const duplicate = !editing && Object.hasOwn(tags, key) && hasRule(tags[key]);
  const styleUnchanged = color === original && trimmedEmoji === originalEmoji.trim();
  const disabled = saving || !key || duplicate || !!source || (!blur && styleUnchanged);
  const available = useMemo(() => {
    if (editing) return [];
    return names.filter((tag) => {
      const rule = ruleKey(tag);
      return !Object.hasOwn(tags, rule) || !(blur ? tags[rule].blurContent : tags[rule].backgroundColor || tags[rule].emoji);
    });
  }, [names, tags, blur, editing, ruleKey]);

  const suggestStyle = async () => {
    if (!key || suggesting) return;
    const tag = name || tagRuleLabel(key).replace(/^#/, "");
    if (!tag) return;
    setSuggesting(true);
    try {
      const { styles } = await aiServiceClient.suggestTagStyles({ tags: [tag] });
      const suggestion = styles.find((style) => style.tag === tag) ?? styles[0];
      if (!suggestion) {
        showErrorToast(t("setting.tags.ai-suggest-failed"));
        return;
      }
      if (suggestion.color) setColor(suggestion.color);
      setEmoji(suggestion.emoji ?? "");
    } catch (error) {
      showErrorToast(getErrorMessage(error, t("setting.tags.ai-suggest-failed")));
    } finally {
      setSuggesting(false);
    }
  };

  // A new name is valid. An empty popup would intercept the next tap in the dialog.
  const query = name.toLowerCase();
  const items = query ? available.filter((tag) => tag.toLowerCase().includes(query)) : available;
  let hint;
  if (duplicate) hint = t("setting.tags.tag-already-exists");
  else if (source) hint = t("setting.tags.inherited", { rule: tagRuleLabel(source) });
  else if (blur) hint = t("setting.tags.blur-inheritance");

  return (
    <form
      className="flex min-w-0 flex-col gap-4"
      onSubmit={(event) => {
        event.preventDefault();
        if (disabled) return;
        if (blur) {
          onSave(key, { blurContent: true });
          return;
        }
        const patch: TagRulePatch = { backgroundColor: color ? hexToColor(color) : undefined };
        if (trimmedEmoji || (editing && tags[editing]?.emoji)) patch.emoji = trimmedEmoji;
        onSave(key, patch);
      }}
    >
      {!editing && (
        <Field.Root>
          <Field.Label>{t("setting.tags.tag-name")}</Field.Label>
          <Combobox.Root
            items={items}
            limit={50}
            disabled={saving}
            inputValue={input}
            filter={null}
            open={open && items.length > 0}
            onOpenChange={setOpen}
            onInputValueChange={(value, details) => {
              if (["input-change", "item-press", "clear-press"].includes(details.reason)) setInput(value);
            }}
          >
            <Combobox.Input placeholder={t("common.search")} autoComplete="off" spellCheck={false} />
            <Combobox.Popup>
              <Combobox.List>
                {(tag: string) => (
                  <Combobox.Item key={tag} value={tag}>
                    <span className="truncate">#{tag}</span>
                  </Combobox.Item>
                )}
              </Combobox.List>
            </Combobox.Popup>
          </Combobox.Root>
          {hint && <Field.Description>{hint}</Field.Description>}
        </Field.Root>
      )}
      {!blur && (
        <>
          <ColorPicker label={label} emoji={trimmedEmoji} color={color} setColor={setColor} saving={saving} />
          <div className="flex flex-wrap items-end gap-2">
            <Field.Root className="min-w-0 flex-1">
              <Field.Label>{t("setting.tags.emoji")}</Field.Label>
              <div className="flex min-w-0 items-center gap-2">
                <Input
                  className="min-w-0 flex-1"
                  value={emoji}
                  maxLength={8}
                  placeholder="🏷️"
                  disabled={saving}
                  onChange={(event) => setEmoji(event.target.value)}
                />
                {emoji && (
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    icon={<XIcon className="mu-icon-sm" />}
                    disabled={saving}
                    onClick={() => setEmoji("")}
                  >
                    {t("common.clear")}
                  </Button>
                )}
              </div>
            </Field.Root>
            {key && (
              <Button
                type="button"
                variant="neutral"
                size="sm"
                icon={<SparklesIcon className="mu-icon-sm" />}
                loading={suggesting}
                disabled={saving || suggesting}
                onClick={() => void suggestStyle()}
              >
                {t("setting.tags.ai-suggest")}
              </Button>
            )}
          </div>
        </>
      )}
      <div className="flex flex-wrap items-center justify-end gap-2">
        <Button type="button" variant="ghost" disabled={saving} onClick={onCancel}>
          {t("common.cancel")}
        </Button>
        <Button type="submit" variant="primary" loading={saving} disabled={disabled}>
          {editing ? t("common.save") : t("setting.tags.add-tag")}
        </Button>
      </div>
    </form>
  );
}
