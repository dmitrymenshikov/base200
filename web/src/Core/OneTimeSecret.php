<?php

declare(strict_types=1);

namespace App\Core;

use Symfony\Component\HttpFoundation\Cookie;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;

/**
 * Passes a plaintext credential through a single short-lived browser cookie.
 *
 * Symfony flashes are stored in panel_sessions (SQLite), so they must never
 * carry a password. The cookie is HttpOnly, SameSite=Lax and is removed on
 * the very next request that reads it.
 */
final class OneTimeSecret
{
    public const NAME = 'B200_ONETIME';

    /** @param array<string, mixed> $data */
    public function set(Response $response, array $data): void
    {
        $json = json_encode($data, JSON_THROW_ON_ERROR);
        $value = rtrim(strtr(base64_encode($json), '+/', '-_'), '=');
        $response->headers->setCookie(new Cookie(
            self::NAME, $value, time() + 120, '/', null, null, true, false, 'lax'
        ));
    }

    /** @return array<string, mixed>|null */
    public function take(Request $request): ?array
    {
        $raw = (string) $request->cookies->get(self::NAME, '');
        if ('' === $raw) {
            return null;
        }
        $json = base64_decode(strtr($raw, '-_', '+/'), true);
        if (false === $json) {
            return null;
        }
        $data = json_decode($json, true);

        return \is_array($data) ? $data : null;
    }

    /** Expire the cookie on the response actually sent to the browser. */
    public function clear(Response $response): void
    {
        $response->headers->setCookie(new Cookie(
            self::NAME, '', time() - 3600, '/', null, null, true, false, 'lax'
        ));
    }
}
