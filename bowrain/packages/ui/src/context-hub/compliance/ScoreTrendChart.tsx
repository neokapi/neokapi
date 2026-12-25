// A compact voice compliance trend (AD-021): what a project's translations
// scored on average at the end of each day, on a fixed 0–100 axis so the slope
// is honest. A day nothing changed on has no point, so the days keep their
// distance on a time axis.
import { Area, AreaChart, CartesianGrid, XAxis, YAxis } from "recharts";
import { t } from "@neokapi/i18n-react/runtime";
import {
  ChartContainer,
  ChartTooltip,
  ChartTooltipContent,
  type ChartConfig,
} from "@neokapi/ui-primitives";
import type { ScoreTrend } from "../../voice/types";

const config: ChartConfig = {
  score: { label: "Avg score", color: "var(--chart-2, oklch(0.6 0.118 184.704))" },
};

const DAY = 24 * 60 * 60 * 1000;

interface Point {
  at: number;
  score: number;
  count: number;
}

/** The days are UTC days, and are named as such wherever the reader is. */
function shortDate(at: number): string {
  return new Date(at).toLocaleDateString(undefined, {
    day: "numeric",
    month: "short",
    timeZone: "UTC",
  });
}

/**
 * trendPoints are the days a trend can show: a day with translations still
 * waiting for their score is left out, because its average holds only part of
 * the project.
 */
export function trendPoints(trends: ScoreTrend[]): Point[] {
  return trends
    .filter((day) => day.waiting === 0)
    .map((day) => ({
      at: Date.parse(day.date),
      score: Math.round(day.avg_score),
      count: day.count,
    }));
}

export function ScoreTrendChart({ points, height = 176 }: { points: Point[]; height?: number }) {
  // One day has no line to draw, so it shows as a dot in the middle.
  const single = points.length === 1;
  return (
    <div style={{ height }} data-slot="voice-trend">
      <ChartContainer config={config} className="h-full w-full">
        <AreaChart data={points} margin={{ left: 0, right: 8, top: 6, bottom: 0 }}>
          <defs>
            <linearGradient id="voiceScoreFill" x1="0" y1="0" x2="0" y2="1">
              <stop offset="5%" stopColor="var(--color-score)" stopOpacity={0.25} />
              <stop offset="95%" stopColor="var(--color-score)" stopOpacity={0} />
            </linearGradient>
          </defs>
          <CartesianGrid vertical={false} strokeDasharray="3 3" className="stroke-border/60" />
          <XAxis
            dataKey="at"
            type="number"
            scale="time"
            domain={single ? [points[0].at - DAY, points[0].at + DAY] : ["dataMin", "dataMax"]}
            ticks={points.map((p) => p.at)}
            interval="preserveStartEnd"
            tickLine={false}
            axisLine={false}
            tick={{ fontSize: 11 }}
            minTickGap={28}
            tickFormatter={shortDate}
          />
          <YAxis
            domain={[0, 100]}
            width={28}
            tickLine={false}
            axisLine={false}
            tick={{ fontSize: 11 }}
            ticks={[0, 50, 100]}
          />
          <ChartTooltip
            content={
              <ChartTooltipContent
                labelFormatter={(at) => {
                  const point = points.find((p) => p.at === Number(at));
                  if (!point) return null;
                  return t("{date}: {count, plural, one {# translation} other {# translations}}", {
                    date: shortDate(point.at),
                    count: point.count,
                  });
                }}
              />
            }
          />
          <Area
            type="monotone"
            dataKey="score"
            stroke="var(--color-score)"
            fill="url(#voiceScoreFill)"
            strokeWidth={2}
            dot={single ? { r: 4, fill: "var(--color-score)" } : false}
          />
        </AreaChart>
      </ChartContainer>
    </div>
  );
}
