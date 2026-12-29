<?php

declare(strict_types=1);

namespace App\Core;

/**
 * Pure-PHP IDN helper (RFC 3492). The panel servers do not require ext-intl,
 * so punycode encode/decode lives here. Domains are stored in their ASCII
 * punycode form for nginx/certbot/DNS and decoded back to Unicode for display.
 */
final class DomainName
{
    private const BASE = 36;
    private const TMIN = 1;
    private const TMAX = 26;
    private const SKEW = 38;
    private const DAMP = 700;
    private const INITIAL_BIAS = 72;
    private const INITIAL_N = 0x80;

    public static function toUnicode(string $domain): string
    {
        $labels = explode('.', $domain);
        foreach ($labels as $i => $label) {
            if (0 !== stripos($label, 'xn--')) {
                continue;
            }
            $decoded = self::decodeLabel(substr($label, 4));
            if (null !== $decoded && '' !== $decoded) {
                $labels[$i] = $decoded;
            }
        }

        return implode('.', $labels);
    }

    public static function toAscii(string $domain): string
    {
        $domain = trim($domain);
        $domain = function_exists('mb_strtolower') ? mb_strtolower($domain, 'UTF-8') : strtolower($domain);
        if ('' === $domain) {
            return '';
        }
        $labels = explode('.', $domain);
        foreach ($labels as $i => $label) {
            if ('' === $label || 1 === preg_match('/^[\x00-\x7f]+$/', $label)) {
                continue;
            }
            $encoded = self::encodeLabel($label);
            if (null !== $encoded) {
                $labels[$i] = 'xn--'.$encoded;
            }
        }

        return implode('.', $labels);
    }

    private static function isAscii(string $value): bool
    {
        return 1 === preg_match('/^[\x00-\x7f]*$/', $value);
    }

    /** @return array<int, int> */
    private static function codePoints(string $value): array
    {
        $chars = preg_split('//u', $value, -1, PREG_SPLIT_NO_EMPTY);
        if (false === $chars) {
            return [];
        }
        $out = [];
        foreach ($chars as $char) {
            $out[] = self::ord($char);
        }

        return $out;
    }

    private static function ord(string $char): int
    {
        if (function_exists('mb_ord')) {
            $cp = mb_ord($char, 'UTF-8');
            if (false !== $cp) {
                return $cp;
            }
        }
        $bytes = array_values(unpack('C*', $char));
        $count = \count($bytes);
        if (1 === $count) {
            return $bytes[0];
        }
        if (2 === $count) {
            return (($bytes[0] & 0x1F) << 6) | ($bytes[1] & 0x3F);
        }
        if (3 === $count) {
            return (($bytes[0] & 0x0F) << 12) | (($bytes[1] & 0x3F) << 6) | ($bytes[2] & 0x3F);
        }

        return (($bytes[0] & 0x07) << 18) | (($bytes[1] & 0x3F) << 12) | (($bytes[2] & 0x3F) << 6) | ($bytes[3] & 0x3F);
    }

    private static function chr(int $cp): string
    {
        if (function_exists('mb_chr')) {
            $char = mb_chr($cp, 'UTF-8');
            if (false !== $char) {
                return $char;
            }
        }
        if ($cp < 0x80) {
            return \chr($cp);
        }
        if ($cp < 0x800) {
            return \chr(0xC0 | ($cp >> 6)).\chr(0x80 | ($cp & 0x3F));
        }
        if ($cp < 0x10000) {
            return \chr(0xE0 | ($cp >> 12)).\chr(0x80 | (($cp >> 6) & 0x3F)).\chr(0x80 | ($cp & 0x3F));
        }

        return \chr(0xF0 | ($cp >> 18)).\chr(0x80 | (($cp >> 12) & 0x3F)).\chr(0x80 | (($cp >> 6) & 0x3F)).\chr(0x80 | ($cp & 0x3F));
    }

    private static function encodeDigit(int $d): string
    {
        return \chr($d < 26 ? 0x61 + $d : 0x30 + $d - 26);
    }

    private static function decodeDigit(string $c): ?int
    {
        $o = \ord($c);
        if ($o >= 0x61 && $o <= 0x7A) {
            return $o - 0x61;
        }
        if ($o >= 0x41 && $o <= 0x5A) {
            return $o - 0x41;
        }
        if ($o >= 0x30 && $o <= 0x39) {
            return $o - 0x30 + 26;
        }

        return null;
    }

    private static function adapt(int $delta, int $numPoints, bool $firstTime): int
    {
        $delta = $firstTime ? intdiv($delta, self::DAMP) : intdiv($delta, 2);
        $delta += intdiv($delta, $numPoints);
        $k = 0;
        while ($delta > intdiv((self::BASE - self::TMIN) * self::TMAX, 2)) {
            $delta = intdiv($delta, self::BASE - self::TMIN);
            $k += self::BASE;
        }

        return $k + intdiv((self::BASE - self::TMIN + 1) * $delta, $delta + self::SKEW);
    }

    private static function encodeLabel(string $label): ?string
    {
        $points = self::codePoints($label);
        $out = '';
        $basic = 0;
        foreach ($points as $cp) {
            if ($cp < 0x80) {
                $out .= \chr($cp);
                ++$basic;
            }
        }
        $h = $basic;
        if ($basic > 0) {
            $out .= '-';
        }
        $n = self::INITIAL_N;
        $delta = 0;
        $bias = self::INITIAL_BIAS;
        $len = \count($points);
        while ($h < $len) {
            $m = 0x7FFFFFFF;
            foreach ($points as $cp) {
                if ($cp >= $n && $cp < $m) {
                    $m = $cp;
                }
            }
            $delta += ($m - $n) * ($h + 1);
            $n = $m;
            foreach ($points as $cp) {
                if ($cp < $n) {
                    ++$delta;
                }
                if ($cp === $n) {
                    $q = $delta;
                    for ($k = self::BASE; ; $k += self::BASE) {
                        $t = $k - $bias;
                        if ($t < self::TMIN) {
                            $t = self::TMIN;
                        } elseif ($t > self::TMAX) {
                            $t = self::TMAX;
                        }
                        if ($q < $t) {
                            break;
                        }
                        $out .= self::encodeDigit($t + (($q - $t) % (self::BASE - $t)));
                        $q = intdiv($q - $t, self::BASE - $t);
                    }
                    $out .= self::encodeDigit($q);
                    $bias = self::adapt($delta, $h + 1, $h === $basic);
                    $delta = 0;
                    ++$h;
                }
            }
            ++$delta;
            ++$n;
        }

        return $out;
    }

    private static function decodeLabel(string $input): ?string
    {
        if ('' === $input) {
            return null;
        }
        $points = [];
        $pos = 0;
        $delim = strrpos($input, '-');
        if (false !== $delim) {
            for ($i = 0; $i < $delim; ++$i) {
                $o = \ord($input[$i]);
                if ($o >= 0x80) {
                    return null;
                }
                $points[] = $o;
            }
            $pos = $delim + 1;
        }
        $n = self::INITIAL_N;
        $i = 0;
        $bias = self::INITIAL_BIAS;
        $len = \strlen($input);
        while ($pos < $len) {
            $oldi = $i;
            $w = 1;
            for ($k = self::BASE; ; $k += self::BASE) {
                if ($pos >= $len) {
                    return null;
                }
                $digit = self::decodeDigit($input[$pos]);
                ++$pos;
                if (null === $digit) {
                    return null;
                }
                $i += $digit * $w;
                $t = $k - $bias;
                if ($t < self::TMIN) {
                    $t = self::TMIN;
                } elseif ($t > self::TMAX) {
                    $t = self::TMAX;
                }
                if ($digit < $t) {
                    break;
                }
                $w *= self::BASE - $t;
            }
            $count = \count($points) + 1;
            $bias = self::adapt($i - $oldi, $count, 0 === $oldi);
            $n += intdiv($i, $count);
            $i %= $count;
            if ($n > 0x10FFFF || ($n >= 0xD800 && $n <= 0xDFFF)) {
                return null;
            }
            array_splice($points, $i, 0, [$n]);
            ++$i;
        }
        $out = '';
        foreach ($points as $cp) {
            $out .= self::chr($cp);
        }

        return $out;
    }
}
