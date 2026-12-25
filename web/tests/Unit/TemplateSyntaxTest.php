<?php

declare(strict_types=1);

namespace App\Tests\Unit;

use PHPUnit\Framework\TestCase;
use Twig\Environment;
use Twig\Loader\FilesystemLoader;
use Twig\TwigFilter;
use Twig\TwigFunction;

/** Compile every template so a missing tag/filter is caught without a browser. */
final class TemplateSyntaxTest extends TestCase
{
    public function testAllTemplatesCompile(): void
    {
        $root = \dirname(__DIR__, 2);
        $loader = new FilesystemLoader($root.'/templates');
        $twig = new Environment($loader, ['strict_variables' => true, 'cache' => false]);
        foreach (['panel_sections', 'panel_version', 'panel_ratio', 'panel_theme', 'path', 'csrf_token', 'is_granted'] as $function) {
            $twig->addFunction(new TwigFunction($function, static fn () => ''));
        }
        $twig->addFunction(new TwigFunction('panel_sysload', static fn () => [
            'ok' => false,
            'cpu' => 0.0,
            'memory_used' => 0,
            'memory_total' => 0,
            'disk_used' => 0,
            'disk_total' => 0,
            'chart' => ['cpu' => '', 'memory' => '', 'disk' => ''],
        ]));
        foreach (['b200_date', 'b200_size', 'b200_status'] as $filter) {
            $twig->addFilter(new TwigFilter($filter, static fn ($value) => (string) $value));
        }

        $iterator = new \RecursiveIteratorIterator(new \RecursiveDirectoryIterator($root.'/templates'));
        $checked = 0;
        foreach ($iterator as $file) {
            if (!$file->isFile() || 'twig' !== $file->getExtension()) {
                continue;
            }
            $name = substr($file->getPathname(), \strlen($root.'/templates/'));
            $twig->load($name);
            ++$checked;
        }
        self::assertGreaterThan(0, $checked);
    }
}
