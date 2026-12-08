<?php

declare(strict_types=1);

namespace App\System;

/**
 * Which optional web tools the installer put on this machine. The marker file
 * is written by install.sh; older installations without it keep both links.
 */
final class InstalledTools
{
    private const MARKER = '/etc/base200/installed-tools';

    public function has(string $tool): bool
    {
        $raw = @file_get_contents(self::MARKER);
        if (false === $raw || '' === trim($raw)) {
            return true;
        }

        return \in_array($tool, preg_split('/\s+/', trim($raw)) ?: [], true);
    }
}
