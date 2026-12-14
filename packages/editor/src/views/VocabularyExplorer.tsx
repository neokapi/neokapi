import { useState, useMemo } from "react";
import {
  TagChipComponent,
  cn,
  getDefaultRegistry,
  type SpanTypeInfo,
  type ColorScheme,
  type SpanInfo,
} from "@neokapi/ui-primitives";
import { ChevronDown } from "lucide-react";
import { t } from "@neokapi/i18n-react/runtime";

// ---------------------------------------------------------------------------
// Types
// ---------------------------------------------------------------------------

interface CategoryGroup {
  category: string;
  types: Array<{ name: string; info: SpanTypeInfo }>;
}

interface VocabularyExplorerProps {
  /** Highlight only types present in this array (filter mode). */
  activeTypes?: string[];
  /** Compact mode hides descriptions and shows fewer details. */
  compact?: boolean;
  /** Called when user clicks a type entry. */
  onTypeSelect?: (typeName: string) => void;
}

// ---------------------------------------------------------------------------
// Category display labels
// ---------------------------------------------------------------------------

/** A vocabulary category's name, in the reader's language. */
function categoryLabel(category: string): string {
  switch (category) {
    case "formatting":
      return t("Text Formatting");
    case "linking":
      return t("Links & References");
    case "media":
      return t("Images & Media");
    case "structure":
      return t("Document Structure");
    case "code":
      return t("Code & Variables");
    case "generic":
      return t("Other");
    default:
      return category;
  }
}

/** What a vocabulary category holds, or null when it has no description. */
function categoryDescription(category: string): string | null {
  switch (category) {
    case "formatting":
      return t(
        "Visual text styles like bold, italic, and underline that should be preserved in translations.",
      );
    case "linking":
      return t(
        "Hyperlinks and cross-references: the linked text is translated but the URL is preserved.",
      );
    case "media":
      return t("Embedded images, videos, and other media that appear inline within text.");
    case "structure":
      return t("Structural elements like line breaks and footnotes that control document layout.");
    case "code":
      return t(
        "Variables, placeholders, and function calls that must not be modified during translation.",
      );
    default:
      return null;
  }
}

// ---------------------------------------------------------------------------
// Helpers
// ---------------------------------------------------------------------------

/** A constraint a code type carries, shown as a badge beside it. */
type ConstraintBadge = "required" | "unique" | "fixed";

const BADGE_COLOR: Record<ConstraintBadge, string> = {
  required: "text-destructive bg-destructive/10 border-destructive/25",
  unique: "text-warning-ink bg-warning/10 border-warning/25",
  fixed: "text-purple-500 bg-purple-500/10 border-purple-500/25",
};

function badgeLabel(badge: ConstraintBadge): string {
  switch (badge) {
    case "required":
      return t("Required");
    case "unique":
      return t("No duplicates");
    case "fixed":
      return t("Fixed position");
  }
}

function badgeDescription(badge: ConstraintBadge): string {
  switch (badge) {
    case "required":
      return t("Must be present in the translation");
    case "unique":
      return t("Cannot be duplicated in the translation");
    case "fixed":
      return t("Must stay in the same relative position");
  }
}

function constraintBadges(info: SpanTypeInfo): ConstraintBadge[] {
  const badges: ConstraintBadge[] = [];
  if (!info.constraints.deletable) badges.push("required");
  if (!info.constraints.cloneable) badges.push("unique");
  if (!info.constraints.reorderable) badges.push("fixed");
  return badges;
}

function makeSpanInfo(
  typeName: string,
  spanType: "opening" | "closing" | "placeholder",
  id: string,
): SpanInfo {
  return { span_type: spanType, type: typeName, id, data: "" };
}

// ---------------------------------------------------------------------------
// Component
// ---------------------------------------------------------------------------

export function VocabularyExplorer({
  activeTypes,
  compact,
  onTypeSelect,
}: VocabularyExplorerProps) {
  const registry = getDefaultRegistry();
  const [expandedCategory, setExpandedCategory] = useState<string | null>(null);

  const groups: CategoryGroup[] = useMemo(() => {
    const cats = registry.categories();
    return cats.map((cat) => {
      const typeNames = registry.typesInCategory(cat);
      return {
        category: cat,
        types: typeNames.map((name) => ({
          name,
          info: registry.lookupOrFallback(name),
        })),
      };
    });
  }, [registry]);

  const toggleCategory = (cat: string) => {
    setExpandedCategory((prev) => (prev === cat ? null : cat));
  };

  return (
    <div className="flex flex-col gap-1">
      {groups.map((group) => {
        const isExpanded = expandedCategory === group.category;
        const hasActiveTypes = activeTypes
          ? group.types.some((entry) => activeTypes.includes(entry.name))
          : true;

        return (
          <div
            key={group.category}
            className={cn(
              "rounded-md border border-border/50 overflow-hidden transition-all",
              !hasActiveTypes && activeTypes && "opacity-40",
            )}
          >
            {/* Category header */}
            <button
              type="button"
              onClick={() => toggleCategory(group.category)}
              className="w-full flex items-center gap-2 px-3 py-2 text-left hover:bg-muted/40 transition-colors"
            >
              <CategoryIcon color={group.types[0]?.info.color} />
              <div className="flex-1 min-w-0">
                <div className="text-xs font-semibold text-foreground">
                  {categoryLabel(group.category)}
                </div>
                {!compact && (
                  <div className="text-[10px] text-muted-foreground leading-tight">
                    {t("{count, plural, one {# type} other {# types}}", {
                      count: group.types.length,
                    })}
                  </div>
                )}
              </div>
              {/* Preview chips for collapsed state */}
              {!isExpanded && (
                <div className="flex items-center gap-0.5 mr-2">
                  {group.types.slice(0, 4).map((entry) => (
                    <TagChipComponent
                      key={entry.name}
                      spanInfo={makeSpanInfo(
                        entry.name,
                        entry.info.chipLabel.placeholder ? "placeholder" : "opening",
                        "p",
                      )}
                      dimmed={activeTypes ? !activeTypes.includes(entry.name) : false}
                    />
                  ))}
                  {group.types.length > 4 && (
                    <span className="text-[10px] text-muted-foreground ml-1">
                      +{group.types.length - 4}
                    </span>
                  )}
                </div>
              )}
              <ChevronDown
                className={cn(
                  "w-3.5 h-3.5 text-muted-foreground transition-transform shrink-0",
                  isExpanded && "rotate-180",
                )}
              />
            </button>

            {/* Expanded type list */}
            {isExpanded && (
              <div className="border-t border-border/30">
                {!compact && categoryDescription(group.category) && (
                  <div className="px-3 py-1.5 text-[11px] text-muted-foreground bg-muted/20 border-b border-border/20">
                    {categoryDescription(group.category)}
                  </div>
                )}
                {group.types.map((entry) => {
                  const isActive = !activeTypes || activeTypes.includes(entry.name);
                  const badges = constraintBadges(entry.info);
                  return (
                    <div
                      key={entry.name}
                      className={cn(
                        "flex items-start gap-3 px-3 py-2 border-b border-border/20 last:border-b-0",
                        "hover:bg-muted/30 transition-colors",
                        onTypeSelect && "cursor-pointer",
                        !isActive && "opacity-40",
                      )}
                      onClick={() => onTypeSelect?.(entry.name)}
                    >
                      {/* Chip previews */}
                      <div className="flex items-center gap-1 pt-0.5 shrink-0">
                        {entry.info.chipLabel.open && (
                          <TagChipComponent spanInfo={makeSpanInfo(entry.name, "opening", "x")} />
                        )}
                        {entry.info.chipLabel.close && (
                          <TagChipComponent spanInfo={makeSpanInfo(entry.name, "closing", "x")} />
                        )}
                        {entry.info.chipLabel.placeholder && !entry.info.chipLabel.open && (
                          <TagChipComponent
                            spanInfo={makeSpanInfo(entry.name, "placeholder", "x")}
                          />
                        )}
                      </div>
                      {/* Type info */}
                      <div className="flex-1 min-w-0">
                        <div className="flex items-center gap-2">
                          {/* The code type's name as its format vocabulary
                              spells it: registry data, not interface copy. */}
                          <span className="text-xs font-medium text-foreground" translate="no">
                            {entry.info.label}
                          </span>
                          <span className="text-[10px] text-muted-foreground font-mono">
                            {entry.name}
                          </span>
                        </div>
                        {/* Constraint badges */}
                        {badges.length > 0 && (
                          <div className="flex items-center gap-1 mt-1">
                            {badges.map((b) => (
                              <span
                                key={b}
                                className={cn(
                                  "text-[9px] px-1.5 py-0.5 rounded border font-medium",
                                  BADGE_COLOR[b],
                                )}
                                title={badgeDescription(b)}
                              >
                                {badgeLabel(b)}
                              </span>
                            ))}
                          </div>
                        )}
                      </div>
                      {/* Formatted preview (how it looks) */}
                      {!compact && (
                        <div className="text-xs text-muted-foreground shrink-0 pt-0.5 font-mono">
                          {entry.info.html.open && entry.info.html.close
                            ? `${entry.info.html.open}…${entry.info.html.close}`
                            : entry.info.html.placeholder || ""}
                        </div>
                      )}
                    </div>
                  );
                })}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}

// ---------------------------------------------------------------------------
// Tiny category icon (colored dot)
// ---------------------------------------------------------------------------

function CategoryIcon({ color }: { color?: ColorScheme }) {
  return (
    <div
      className="w-2.5 h-2.5 rounded-full shrink-0"
      style={{
        backgroundColor: color?.text || "var(--text-muted)",
        opacity: 0.8,
      }}
    />
  );
}
