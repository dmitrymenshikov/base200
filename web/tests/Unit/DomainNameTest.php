<?php

declare(strict_types=1);

namespace App\Tests\Unit;

use App\Core\DomainName;
use PHPUnit\Framework\TestCase;

final class DomainNameTest extends TestCase
{
    public function testCyrillicDomainRoundTrip(): void
    {
        self::assertSame('xn--e1afmkfd.xn--p1ai', DomainName::toAscii('Пример.РФ'));
        self::assertSame('пример.рф', DomainName::toUnicode('xn--e1afmkfd.xn--p1ai'));
        self::assertSame('www.пример.рф', DomainName::toUnicode('www.xn--e1afmkfd.xn--p1ai'));
        self::assertSame('example.com', DomainName::toAscii('EXAMPLE.COM'));
        self::assertSame('bad.xn--', DomainName::toUnicode('bad.xn--'));
    }
}
