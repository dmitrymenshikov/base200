<?php

declare(strict_types=1);

namespace App\Dashboard\Service;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;

/**
 * Short-lived, file-backed snapshot of the header load indicators.
 *
 * The Go daemon keeps metrics in memory, but rendering a page must not show
 * an empty header while the browser waits for its first poll. Both the Twig
 * layout and /metrics/live read this snapshot, so one fresh sample is shared
 * by every page render and every poll. A slow or temporarily down core never
 * blocks the UI: the last good sample is served as stale until it recovers.
 */
final class MetricsSnapshot
{
    private const PATH = '/api/v1/metrics?minutes=10';

    public function __construct(
        private readonly CoreApi $core,
        private readonly string $cacheFile,
        private readonly int $ttl = 5,
    ) {
    }

    /**
     * Display payload: cpu, memory and disk values plus SVG chart points.
     * Never throws — an unavailable core yields an empty payload, not a 500.
     *
     * @return array<string, mixed>
     */
    public function get(): array
    {
        $cached = $this->read();
        if (null !== $cached && $cached['age'] < $this->ttl) {
            return $cached['payload'];
        }

        $fresh = $this->refresh();
        if (null !== $fresh) {
            return $fresh;
        }

        // A few seconds of staleness is much better than an empty header.
        return null !== $cached ? $cached['payload'] : $this->empty();
    }

    /** @return array<string, mixed> */
    private function refresh(): ?array
    {
        $lock = @fopen($this->cacheFile.'.lock', 'c');
        if (false === $lock) {
            return null;
        }
        if (!flock($lock, \LOCK_EX | \LOCK_NB)) {
            // Another request is already refreshing; serve what we have.
            fclose($lock);

            return null;
        }

        try {
            // Local Unix socket: a bounded wait keeps page rendering fast even
            // when the daemon is stuck. Generic core calls keep their own
            // timeouts, these arguments are optional.
            $data = $this->core->request('GET', self::PATH, null, null, 1, 2);
            if (!\is_array($data)) {
                return null;
            }
            $payload = $this->build($data);
            $this->write($payload);

            return $payload;
        } catch (\Throwable) {
            // CoreApiException, JSON errors and a missing cache directory are
            // all diagnostic cases: the caller falls back to the stale sample.
            return null;
        } finally {
            flock($lock, \LOCK_UN);
            fclose($lock);
        }
    }

    /**
     * @param array<string, mixed> $data
     * @return array<string, mixed>
     */
    private function build(array $data): array
    {
        $latest = \is_array($data['latest'] ?? null) ? $data['latest'] : [];
        $history = \is_array($data['history'] ?? null) ? $data['history'] : [];
        $disk = $this->diskSample($latest);

        return [
            'ok' => true,
            'cpu' => (float) ($latest['cpu']['used_percent'] ?? 0),
            'memory' => (float) ($latest['memory']['used_percent'] ?? 0),
            'memory_used' => (int) ($latest['memory']['used'] ?? 0),
            'memory_total' => (int) ($latest['memory']['total'] ?? 0),
            'disk_used' => (int) ($disk['used'] ?? 0),
            'disk_total' => (int) ($disk['total'] ?? 0),
            'disk_used_percent' => (float) ($disk['used_percent'] ?? 0),
            'disk_mount' => (string) ($disk['mount'] ?? ''),
            'chart' => $this->chart($history, 240, 60),
        ];
    }

    /** @return array{age: float, payload: array<string, mixed>}|null */
    private function read(): ?array
    {
        $raw = @file_get_contents($this->cacheFile);
        if (false === $raw || '' === $raw) {
            return null;
        }
        try {
            $decoded = json_decode($raw, true, 512, \JSON_THROW_ON_ERROR);
        } catch (\JsonException) {
            return null;
        }
        if (!\is_array($decoded) || !isset($decoded['time']) || !\is_array($decoded['payload'] ?? null)) {
            return null;
        }
        $age = microtime(true) - (float) $decoded['time'];
        if ($age < 0 || $age > 86400) {
            return null;
        }

        return ['age' => $age, 'payload' => $decoded['payload']];
    }

    /** @param array<string, mixed> $payload */
    private function write(array $payload): void
    {
        $dir = \dirname($this->cacheFile);
        if (!\is_dir($dir)) {
            @mkdir($dir, 0770, true);
        }
        $tmp = @tempnam($dir, '.metrics-');
        if (false === $tmp) {
            return;
        }
        $json = json_encode(['time' => microtime(true), 'payload' => $payload], \JSON_THROW_ON_ERROR);
        if (false === @file_put_contents($tmp, $json, \LOCK_EX)) {
            @unlink($tmp);

            return;
        }
        @chmod($tmp, 0640);
        if (!@rename($tmp, $this->cacheFile)) {
            @unlink($tmp);
        }
    }

    /** @return array<string, mixed> */
    private function empty(): array
    {
        return [
            'ok' => false,
            'cpu' => 0.0,
            'memory' => 0.0,
            'memory_used' => 0,
            'memory_total' => 0,
            'disk_used' => 0,
            'disk_total' => 0,
            'disk_used_percent' => 0.0,
            'disk_mount' => '',
            'chart' => ['cpu' => '', 'memory' => '', 'disk' => '', 'labels' => ['start' => '—', 'middle' => '—', 'end' => '—'], 'count' => 0, 'times' => [], 'cpu_values' => [], 'memory_values' => [], 'disk_values' => []],
        ];
    }

    /** The root filesystem is what matters for the panel; fall back to the first real disk. */
    private function diskSample(array $sample): ?array
    {
        $disks = $sample['disks'] ?? null;
        if (!\is_array($disks)) {
            return null;
        }
        foreach ($disks as $disk) {
            if (\is_array($disk) && ($disk['mount'] ?? '') === '/') {
                return $disk;
            }
        }
        foreach ($disks as $disk) {
            if (\is_array($disk) && ($disk['total'] ?? 0) > 0) {
                return $disk;
            }
        }

        return null;
    }

    /**
     * Builds SVG polylines from metric samples. No JS chart library is used:
     * the data is reduced server-side and drawn with plain SVG + CSS.
     *
     * @param array<mixed> $history
     * @return array{cpu: string, memory: string, disk: string, labels: array<string, string>, count: int}
     */
    public function chart(array $history, int $width = 600, int $height = 140): array
    {
        $samples = [];
        foreach ($history as $sample) {
            if (\is_array($sample)) {
                $samples[] = $sample;
            }
        }
        $total = \count($samples);
        if ($total > 120) {
            $step = (int) ceil($total / 120);
            $samples = array_values(array_filter($samples, static fn (int $i) => 0 === $i % $step, \ARRAY_FILTER_USE_KEY));
        }
        $count = \count($samples);
        $cpu = [];
        $memory = [];
        $disk = [];
        foreach ($samples as $i => $sample) {
            $x = $count > 1 ? (int) round($i / ($count - 1) * $width) : 0;
            $cpuValue = (float) ($sample['cpu']['used_percent'] ?? 0);
            $memValue = (float) ($sample['memory']['used_percent'] ?? 0);
            $diskSample = $this->diskSample($sample);
            $diskValue = null === $diskSample ? 0.0 : (float) ($diskSample['used_percent'] ?? 0);
            $cpu[] = $x.','.($height - (int) round(min(100.0, max(0.0, $cpuValue)) * $height / 100));
            $memory[] = $x.','.($height - (int) round(min(100.0, max(0.0, $memValue)) * $height / 100));
            $disk[] = $x.','.($height - (int) round(min(100.0, max(0.0, $diskValue)) * $height / 100));
        }
        $labels = ['start' => '—', 'middle' => '—', 'end' => '—'];
        if ($count > 0) {
            $first = (string) ($samples[0]['time'] ?? '');
            $last = (string) ($samples[$count - 1]['time'] ?? '');
            $mid = (string) ($samples[(int) ($count / 2)]['time'] ?? '');
            $labels = [
                'start' => $this->clock($first),
                'middle' => $this->clock($mid),
                'end' => $this->clock($last),
            ];
        }

        $times = [];
        $cpuValues = [];
        $memoryValues = [];
        $diskValues = [];
        foreach ($samples as $sample) {
            $times[] = $this->clock((string) ($sample['time'] ?? ''));
            $cpuValues[] = round(min(100.0, max(0.0, (float) ($sample['cpu']['used_percent'] ?? 0))), 1);
            $memoryValues[] = round(min(100.0, max(0.0, (float) ($sample['memory']['used_percent'] ?? 0))), 1);
            $diskSample = $this->diskSample($sample);
            $diskValues[] = null === $diskSample ? 0.0 : round(min(100.0, max(0.0, (float) ($diskSample['used_percent'] ?? 0))), 1);
        }

        return [
            'cpu' => implode(' ', $cpu),
            'memory' => implode(' ', $memory),
            'disk' => implode(' ', $disk),
            'labels' => $labels,
            'count' => $count,
            'times' => $times,
            'cpu_values' => $cpuValues,
            'memory_values' => $memoryValues,
            'disk_values' => $diskValues,
        ];
    }

    private function clock(string $iso): string
    {
        $time = strtotime($iso);

        return false === $time ? '—' : date('H:i', $time);
    }
}
