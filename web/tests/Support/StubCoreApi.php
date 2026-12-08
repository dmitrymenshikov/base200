<?php

declare(strict_types=1);

namespace App\Tests\Support;

use App\Core\CoreApi;

/** In-memory stand-in for the Unix-socket core used by functional tests. */
final class StubCoreApi extends CoreApi
{
    /**
     * Recorded calls are static because the test container and the controller
     * may hold different instances of this service.
     *
     * @var array<int, array{method: string, path: string, body: ?array}>
     */
    public static array $calls = [];

    /**
     * Responses are static for the same reason as $calls: the test container
     * and the controller can hold different service instances.
     *
     * @var array<string, array<string, mixed>>
     */
    public static array $responses = [];

    public function __construct()
    {
        parent::__construct('/nonexistent/core.sock');
    }

    public function request(string $method, string $path, ?array $body = null, ?string $token = null, int $connectTimeout = 3, int $readTimeout = 4): array
    {
        self::$calls[] = ['method' => $method, 'path' => $path, 'body' => $body];
        if ('POST' === $method && '/api/v1/auth/login' === $path) {
            return [
                'token' => 'test-token',
                'user' => ['id' => 1, 'username' => 'admin', 'role' => 'admin'],
            ];
        }
        foreach (self::$responses as $fragment => $response) {
            if (str_contains($path, $fragment)) {
                return $response;
            }
        }

        return [];
    }
}
