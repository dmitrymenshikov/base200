<?php

declare(strict_types=1);

namespace App\Tests\Unit;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;
use App\Dashboard\Service\MetricsSnapshot;
use App\Tests\Support\StubCoreApi;
use PHPUnit\Framework\TestCase;

final class MetricsSnapshotTest extends TestCase
{
    private string $cacheFile;

    protected function setUp(): void
    {
        $file = tempnam(sys_get_temp_dir(), 'b200-metrics-');
        self::assertIsString($file);
        $this->cacheFile = $file;
        StubCoreApi::$calls = [];
        StubCoreApi::$responses = [];
    }

    protected function tearDown(): void
    {
        @unlink($this->cacheFile);
        @unlink($this->cacheFile.'.lock');
    }

    public function testSnapshotIsCachedAndSurvivesCoreFailure(): void
    {
        StubCoreApi::$responses['/api/v1/metrics'] = [
            'latest' => [
                'cpu' => ['used_percent' => 12.5],
                'memory' => ['used' => 2 * 1024 ** 3, 'total' => 8 * 1024 ** 3, 'used_percent' => 25.0],
                'disks' => [['mount' => '/', 'used' => 10 * 1024 ** 3, 'total' => 100 * 1024 ** 3, 'used_percent' => 10.0]],
            ],
            'history' => [],
        ];

        $snapshot = new MetricsSnapshot(new StubCoreApi(), $this->cacheFile, 60);
        $first = $snapshot->get();
        self::assertTrue($first['ok']);
        self::assertSame(12.5, $first['cpu']);
        self::assertSame(2 * 1024 ** 3, $first['memory_used']);
        $calls = \count(StubCoreApi::$calls);
        self::assertGreaterThan(0, $calls);

        // Rendering more pages within the TTL must not call the daemon again.
        self::assertEquals($first, $snapshot->get());
        self::assertCount($calls, StubCoreApi::$calls);

        // A down core must keep the last good numbers, not show empty dashes.
        $down = new class('/nonexistent/core.sock') extends CoreApi {
            public function request(string $method, string $path, ?array $body = null, ?string $token = null, int $connectTimeout = 3, int $readTimeout = 4): array
            {
                throw new CoreApiException('core is down');
            }
        };
        $stale = (new MetricsSnapshot($down, $this->cacheFile, 0))->get();
        self::assertTrue($stale['ok']);
        self::assertSame($first['cpu'], $stale['cpu']);
        self::assertSame($first['memory_used'], $stale['memory_used']);
    }
}
