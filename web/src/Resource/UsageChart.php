<?php

declare(strict_types=1);

namespace App\Resource;

/**
 * Server-side SVG chart for a site's request latency: average and p95 lines
 * scaled in milliseconds, no JS chart library (same approach as the
 * dashboard's MetricsSnapshot).
 */
final class UsageChart
{
    private const MAX_POINTS = 120;

    /**
     * @param array<int, mixed> $points API points: time, requests, avg_ms, p95_ms
     *
     * @return array{avg: string, p95: string, count: int, labels: array<string, string>, scale_label: string}
     */
    public function build(array $points, string $window, int $width = 600, int $height = 160): array
    {
        $points = array_values(array_filter($points, 'is_array'));
        $total = \count($points);
        if ($total > self::MAX_POINTS) {
            $step = (int) ceil($total / self::MAX_POINTS);
            $points = array_values(array_filter($points, static fn (int $i): bool => 0 === $i % $step, \ARRAY_FILTER_USE_KEY));
        }
        $count = \count($points);

        $peak = 0.0;
        foreach ($points as $point) {
            $peak = max($peak, (float) ($point['p95_ms'] ?? 0), (float) ($point['avg_ms'] ?? 0));
        }
        $scale = $this->niceScale($peak);

        $avg = [];
        $p95 = [];
        $times = [];
        foreach ($points as $i => $point) {
            $x = $count > 1 ? (int) round($i / ($count - 1) * $width) : 0;
            $avgValue = min($scale, max(0.0, (float) ($point['avg_ms'] ?? 0)));
            $p95Value = min($scale, max(0.0, (float) ($point['p95_ms'] ?? 0)));
            $avg[] = $x.','.($height - (int) round($avgValue * $height / $scale));
            $p95[] = $x.','.($height - (int) round($p95Value * $height / $scale));
            $times[] = $this->stamp((string) ($point['time'] ?? ''), $window);
        }
        $labels = ['start' => '—', 'middle' => '—', 'end' => '—'];
        if ($count > 0) {
            $labels = [
                'start' => $times[0],
                'middle' => $times[(int) ($count / 2)],
                'end' => $times[$count - 1],
            ];
        }

        return [
            'avg' => implode(' ', $avg),
            'p95' => implode(' ', $p95),
            'count' => $count,
            'labels' => $labels,
            'scale_label' => number_format($scale, 0, ',', ' ').' мс',
        ];
    }

    /**
     * Relative change between the current and the previous window.
     *
     * @return array{dir: string, percent: int, available: bool}
     */
    public function trend(mixed $current, mixed $previous): array
    {
        $cur = (float) $current;
        $old = (float) $previous;
        if ($old <= 0.0) {
            return ['dir' => 'flat', 'percent' => 0, 'available' => false];
        }
        $percent = (int) round(($cur - $old) / $old * 100);
        $dir = $percent > 0 ? 'up' : ($percent < 0 ? 'down' : 'flat');

        return ['dir' => $dir, 'percent' => abs($percent), 'available' => true];
    }

    private function niceScale(float $peak): float
    {
        if ($peak <= 0) {
            return 10.0;
        }
        $magnitude = 10 ** floor(log10($peak));
        foreach ([1, 2, 5, 10] as $mult) {
            if ($mult * $magnitude >= $peak) {
                return (float) ($mult * $magnitude);
            }
        }

        return 10 * $magnitude;
    }

    private function stamp(string $iso, string $window): string
    {
        $time = strtotime($iso);
        if (false === $time) {
            return '—';
        }

        return \in_array($window, ['1h', '24h'], true) ? date('H:i', $time) : date('d.m H:i', $time);
    }
}
