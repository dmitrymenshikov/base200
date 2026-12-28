<?php

declare(strict_types=1);

namespace App\Core;

use App\Core\Exception\CoreApiException;

/**
 * Thin client for the Go daemon's local Unix-socket API.
 *
 * The panel never connects to PostgreSQL/Redis/Memcached. If the daemon is
 * down this client throws CoreApiException and the UI still renders with a
 * diagnostic banner and the last known state from panel.db.
 */
class CoreApi
{
    public function __construct(private readonly string $socketPath)
    {
    }

    /**
     * Reject anything that could inject a second HTTP header/request line,
     * including percent-encoded CRLF and spaces. Every path sent to the core
     * must be a plain API path with optional query string.
     */
    public static function isSafePath(string $path): bool
    {
        if ('' === $path || '/' !== $path[0]) {
            return false;
        }
        if (1 === preg_match('/[\x00-\x20\x7f]/', $path)) {
            return false;
        }
        if (1 === preg_match('/%(?:0d|0a|00)/i', $path)) {
            return false;
        }

        return 1 === preg_match('#^/[A-Za-z0-9_/.~:@?&=,%$+*-]*$#', $path);
    }

    /**
     * @param int $connectTimeout socket connect timeout in seconds
     * @param int $readTimeout    stream read timeout in seconds
     * @return array<string, mixed>
     */
    public function request(string $method, string $path, ?array $body = null, ?string $token = null, int $connectTimeout = 3, int $readTimeout = 4): array
    {
        if (!self::isSafePath($path)) {
            throw new CoreApiException('Unsafe API path', 400, 'unsafe_path');
        }

        $errno = 0;
        $error = '';
        $socket = @stream_socket_client('unix://'.$this->socketPath, $errno, $error, $connectTimeout);
        if (false === $socket) {
            throw new CoreApiException('API daemon is unreachable: '.$error, 502, 'daemon_down');
        }

        $payload = null === $body ? '' : json_encode($body, JSON_THROW_ON_ERROR);
        $head = strtoupper($method).' '.$path." HTTP/1.1\r\n"
            ."Host: base200\r\n"
            ."Accept: application/json\r\n"
            ."Connection: close\r\n";
        if ('' !== $payload) {
            $head .= "Content-Type: application/json\r\nContent-Length: ".\strlen($payload)."\r\n";
        }
        if (null !== $token && '' !== $token) {
            $head .= 'Authorization: Bearer '.$token."\r\n";
        }

        stream_set_timeout($socket, $readTimeout);
        $out = $head."\r\n".$payload;
        $total = \strlen($out);
        $written = 0;
        while ($written < $total) {
            $n = @fwrite($socket, substr($out, $written));
            if (false === $n || 0 === $n) {
                fclose($socket);
                throw new CoreApiException('Could not send the whole request to the API daemon', 502, 'short_write');
            }
            $written += $n;
        }
        $raw = stream_get_contents($socket);
        $meta = stream_get_meta_data($socket);
        fclose($socket);
        if (false === $raw || '' === $raw) {
            if (true === ($meta['timed_out'] ?? false)) {
                throw new CoreApiException('API daemon did not respond within '.$readTimeout.'s', 504, 'timeout');
            }
            throw new CoreApiException('API daemon returned an empty response', 502, 'empty_response');
        }

        $separator = strpos($raw, "\r\n\r\n");
        if (false === $separator) {
            throw new CoreApiException('Malformed API response', 502, 'malformed_response');
        }
        $headers = substr($raw, 0, $separator);
        $content = substr($raw, $separator + 4);
        $status = 0;
        if (preg_match('#^HTTP/[\d.]+ (\d{3})#', $headers, $m)) {
            $status = (int) $m[1];
        }
        if (1 === preg_match('/^Transfer-Encoding:\s*chunked/im', $headers)) {
            $content = $this->dechunk($content);
        }

        if ('' === trim($content)) {
            // Successful mutations may answer 204 No Content.
            $decoded = [];
        } else {
            try {
                $decoded = json_decode($content, true, 512, JSON_THROW_ON_ERROR);
            } catch (\JsonException) {
                throw new CoreApiException('API daemon returned invalid JSON', 502, 'invalid_json');
            }
        }
        $data = \is_array($decoded) ? $decoded : [];
        if ($status >= 400) {
            $message = $data['error']['message'] ?? ('API returned HTTP '.$status);
            $code = $data['error']['code'] ?? 'api_error';

            throw new CoreApiException((string) $message, $status, (string) $code);
        }

        return $data;
    }

    /**
     * Streams a binary API response (e.g. a backup archive) into a local file.
     * Unlike request() it does not JSON-decode the body and uses a generous
     * read timeout so large archives are not cut off.
     */
    public function downloadToFile(string $path, string $target, ?string $token = null): void
    {
        if (!self::isSafePath($path)) {
            throw new CoreApiException('Unsafe API path', 400, 'unsafe_path');
        }
        $errno = 0;
        $error = '';
        $socket = @stream_socket_client('unix://'.$this->socketPath, $errno, $error, 3);
        if (false === $socket) {
            throw new CoreApiException('API daemon is unreachable: '.$error, 502, 'daemon_down');
        }
        stream_set_timeout($socket, 300);
        $head = 'GET '.$path." HTTP/1.1\r\nHost: base200\r\nAccept: application/octet-stream\r\nConnection: close\r\n";
        if (null !== $token && '' !== $token) {
            $head .= 'Authorization: Bearer '.$token."\r\n";
        }
        $out = $head."\r\n";
        $total = \strlen($out);
        $written = 0;
        while ($written < $total) {
            $n = @fwrite($socket, substr($out, $written));
            if (false === $n || 0 === $n) {
                fclose($socket);
                throw new CoreApiException('Could not send the whole request to the API daemon', 502, 'short_write');
            }
            $written += $n;
        }

        $file = @fopen($target, 'wb');
        if (false === $file) {
            fclose($socket);
            throw new CoreApiException('Cannot create download target', 500, 'download_target');
        }
        $headers = '';
        while (false === strpos($headers, "\r\n\r\n") && !feof($socket)) {
            $chunk = fread($socket, 4096);
            if (false === $chunk || '' === $chunk) {
                break;
            }
            $headers .= $chunk;
        }
        $separator = strpos($headers, "\r\n\r\n");
        if (false === $separator) {
            fclose($file);
            fclose($socket);
            throw new CoreApiException('Malformed API response', 502, 'malformed_response');
        }
        $headText = substr($headers, 0, $separator);
        $body = substr($headers, $separator + 4);
        $status = 0;
        if (preg_match('#^HTTP/[\d.]+ (\d{3})#', $headText, $m)) {
            $status = (int) $m[1];
        }
        if ($status >= 400) {
            while (!feof($socket)) {
                $chunk = fread($socket, 65536);
                if (false === $chunk) {
                    break;
                }
                $body .= $chunk;
            }
            fclose($file);
            fclose($socket);
            $message = 'API returned HTTP '.$status;
            try {
                $decoded = json_decode($body, true, 512, JSON_THROW_ON_ERROR);
                $message = $decoded['error']['message'] ?? $message;
            } catch (\JsonException) {
            }
            throw new CoreApiException((string) $message, $status, 'download_failed');
        }
        fwrite($file, $body);
        while (!feof($socket)) {
            $chunk = fread($socket, 65536);
            if (false === $chunk) {
                break;
            }
            fwrite($file, $chunk);
        }
        fclose($file);
        fclose($socket);
    }

    /** @return array{token: string, user: array<string, mixed>} */
    public function login(string $username, string $password): array
    {
        /** @var array{token: string, user: array<string, mixed>} $data */
        $data = $this->request('POST', '/api/v1/auth/login', [
            'username' => $username,
            'password' => $password,
            'name' => 'web-panel',
        ]);
        if (!isset($data['token']) || !\is_string($data['token'])) {
            throw new CoreApiException('Login response did not include a token', 502, 'bad_login_response');
        }

        return $data;
    }

    private function dechunk(string $content): string
    {
        $out = '';
        while ('' !== $content) {
            $end = strpos($content, "\r\n");
            if (false === $end) {
                break;
            }
            $size = hexdec(trim(substr($content, 0, $end)));
            if (!\is_int($size) || 0 === $size) {
                break;
            }
            $out .= substr($content, $end + 2, $size);
            $content = substr($content, $end + 2 + $size + 2);
        }

        return $out;
    }
}
