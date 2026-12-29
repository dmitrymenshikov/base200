<?php

declare(strict_types=1);

namespace App\Twig;

use App\Core\CoreApi;
use App\Core\DomainName;
use App\Dashboard\Service\MetricsSnapshot;
use App\Resource\ResourceRegistry;
use App\Security\Service\ThemePreference;
use Symfony\Component\Security\Core\Authorization\AuthorizationCheckerInterface;
use Twig\Extension\AbstractExtension;
use Twig\TwigFilter;
use Twig\TwigFunction;

/** Shared view helpers: sidebar definitions, static asset version, formatting. */
final class PanelExtension extends AbstractExtension
{
    public function __construct(
        private readonly ResourceRegistry $registry,
        private readonly AuthorizationCheckerInterface $auth,
        private readonly MetricsSnapshot $metrics,
        private readonly ThemePreference $theme,
        private readonly CoreApi $core,
    ) {
    }

    /** @return array<int, TwigFilter> */
    public function getFilters(): array
    {
        return [
            new TwigFilter('b200_date', $this->date(...)),
            new TwigFilter('b200_size', $this->size(...)),
            new TwigFilter('b200_status', $this->status(...)),
            new TwigFilter('b200_idn', $this->idn(...)),
        ];
    }

    /** @return array<int, TwigFunction> */
    public function getFunctions(): array
    {
        return [
            new TwigFunction('panel_sections', $this->sections(...)),
            new TwigFunction('panel_version', $this->version(...)),
            new TwigFunction('panel_core_version', $this->coreVersion(...)),
            new TwigFunction('panel_sysload', $this->sysload(...)),
            new TwigFunction('panel_ratio', $this->ratio(...)),
            new TwigFunction('panel_theme', $this->currentTheme(...)),
        ];
    }

    public function currentTheme(): string
    {
        return $this->theme->current();
    }

    /**
     * Header load indicators from the shared snapshot: rendering a page never
     * waits for the browser's first poll, and a down core still shows the last
     * known values instead of empty placeholders.
     *
     * @return array<string, mixed>
     */
    public function sysload(): array
    {
        return $this->metrics->get();
    }

    /** Formats used/total in one unit, exactly like admin.js does on refresh. */
    public function ratio(mixed $used, mixed $total): string
    {
        if (!\is_numeric($total) || (float) $total <= 0) {
            return '—';
        }
        $bytes = (float) $total;
        $units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
        $i = 0;
        while ($bytes >= 1024 && $i < \count($units) - 1) {
            $bytes /= 1024;
            ++$i;
        }
        $scale = 1024 ** $i;

        return number_format((float) $used / $scale, 1, '.', '').'/'.number_format($bytes, 1, '.', '').' '.$units[$i];
    }

    /** @return array<string, array<string, mixed>> */
    public function sections(): array
    {
        $sections = [];
        foreach ($this->registry->all() as $key => $definition) {
            if (($definition['admin_only'] ?? false) && !$this->auth->isGranted('ROLE_ADMIN')) {
                continue;
            }
            $sections[$key] = $definition;
        }

        return $sections;
    }

    public function version(): string
    {
        $version = getenv('APP_VERSION');
        $version = \is_string($version) && '' !== $version ? $version : '1';
        // The web package can be republished without bumping VERSION (e.g. a
        // UI-only fix). Bust the CSS/JS cache from the asset mtimes so clients
        // do not keep the previous stylesheet after such an update.
        $dir = \dirname(__DIR__, 2).'/public/admin';
        $stamp = '';
        foreach (['admin.css', 'admin.js', 'dashboard.css', 'dashboard.js'] as $file) {
            $mtime = @filemtime($dir.'/'.$file);
            if (false !== $mtime) {
                $stamp .= $mtime.'.';
            }
        }

        return '' !== $stamp ? $version.'-'.\substr(md5($stamp), 0, 8) : $version;
    }

    /** Core build version shown in the sidebar; a down core yields a dash. */
    public function coreVersion(): string
    {
        try {
            $status = $this->core->request('GET', '/api/v1/system/status', null, null, 1, 1);
            $version = trim((string) ($status['version'] ?? ''));

            return '' !== $version ? $version : '—';
        } catch (\Throwable) {
            return '—';
        }
    }

    /** Decodes punycode labels so domains are shown in their native script. */
    public function idn(mixed $value): string
    {
        if (\is_array($value)) {
            return implode(', ', array_map(fn (mixed $item): string => $this->idn($item), $value));
        }

        return DomainName::toUnicode((string) $value);
    }

    public function date(mixed $value): string
    {
        if (null === $value || '' === $value) {
            return '—';
        }
        $time = \is_numeric($value) ? (int) $value : strtotime((string) $value);

        return false === $time ? (string) $value : date('d.m.Y H:i', $time);
    }

    public function size(mixed $value): string
    {
        if (!\is_numeric($value)) {
            return '—';
        }
        $bytes = (float) $value;
        $units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
        $i = 0;
        while ($bytes >= 1024 && $i < \count($units) - 1) {
            $bytes /= 1024;
            ++$i;
        }

        return \sprintf('%s %s', $i > 0 ? number_format($bytes, 1, '.', ' ') : (int) $bytes, $units[$i]);
    }

    public function status(mixed $value): string
    {
        $map = [
            'active' => 'активен', 'inactive' => 'остановлен', 'not_installed' => 'не установлен',
            'done' => 'готов', 'failed' => 'ошибка', 'queued' => 'в очереди',
            'running' => 'выполняется', 'revoked' => 'отозван', 'expired' => 'истёк',
            'enabled' => 'включено', 'disabled' => 'выключено', 'pending' => 'ожидание',
            'ok' => 'в порядке', 'warning' => 'внимание', 'error' => 'ошибка', 'unknown' => 'неизвестно',
        ];
        $key = (string) $value;

        return $map[$key] ?? $key;
    }
}
