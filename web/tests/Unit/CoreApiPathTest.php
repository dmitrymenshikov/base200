<?php

declare(strict_types=1);

namespace App\Tests\Unit;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;
use PHPUnit\Framework\TestCase;

final class CoreApiPathTest extends TestCase
{
    public function testEncodedCrLfIsRejectedBeforeAnySocketIsOpened(): void
    {
        $path = '/api/v1/sites/1%0d%0aX-Injected:%20yes';
        self::assertFalse(CoreApi::isSafePath($path));

        $core = new CoreApi('/nonexistent/core.sock');
        try {
            $core->request('GET', $path);
            self::fail('Unsafe path must be rejected');
        } catch (CoreApiException $e) {
            self::assertSame('unsafe_path', $e->errorCode);
        }
    }

    public function testSpacesAndRawNewlinesAreRejected(): void
    {
        self::assertFalse(CoreApi::isSafePath('/api/v1/sites/1 HTTP/1.1'));
        self::assertFalse(CoreApi::isSafePath("/api/v1/sites/1\r\nGET /admin"));
        self::assertTrue(CoreApi::isSafePath('/api/v1/sites/1/apply?limit=25'));
    }
}
