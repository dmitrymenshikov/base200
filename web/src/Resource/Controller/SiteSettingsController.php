<?php

declare(strict_types=1);

namespace App\Resource\Controller;

use App\Core\CoreApi;
use App\Core\DomainName;
use App\Core\Exception\CoreApiException;
use App\Resource\AbstractPanelController;
use App\Resource\SiteFeatures;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\HttpKernel\Exception\BadRequestHttpException;
use Symfony\Component\Routing\Attribute\Route;

/**
 * Tabbed site settings: one page and one form per concern instead of one
 * monolithic site edit form. Every tab saves only its own fields/features.
 */
final class SiteSettingsController extends AbstractPanelController
{
    private const TABS = [
        'main' => 'Основные',
        'ssl' => 'SSL и HTTPS',
        'php' => 'PHP',
        'compression' => 'Сжатие ответов',
        'cache' => 'Кэширование статики',
        'security' => 'Защита',
        'redirects' => 'Перенаправления',
        'errors' => 'Страницы ошибок',
        'basic-auth' => 'Basic Auth',
        'workers' => 'Воркеры',
        'connections' => 'Подключения',
        'sftp' => 'SFTP',
    ];

    private const NAV = [
        ['title' => 'Сайт', 'tabs' => [
            'main' => 'Основные', 'ssl' => 'SSL и HTTPS', 'php' => 'PHP',
            'redirects' => 'Перенаправления', 'errors' => 'Страницы ошибок',
        ]],
        ['title' => 'Производительность', 'tabs' => ['compression' => 'Сжатие ответов', 'cache' => 'Кэширование статики']],
        ['title' => 'Безопасность', 'tabs' => ['security' => 'Защита', 'basic-auth' => 'Basic Auth']],
        ['title' => 'Доступ и интеграции', 'tabs' => ['sftp' => 'SFTP', 'workers' => 'Воркеры', 'connections' => 'Подключения']],
    ];

    public function __construct(
        CoreApi $core,
        private readonly SiteFeatures $siteFeatures,
    ) {
        parent::__construct($core);
    }

    #[Route('/r/sites/{id}/settings', name: 'panel_site_settings_index', methods: ['GET'], requirements: ['id' => '\d+'])]
    public function index(string $id): Response
    {
        return $this->redirectToRoute('panel_site_settings', ['id' => $id, 'tab' => 'main']);
    }

    #[Route('/r/sites/{id}/settings/{tab}', name: 'panel_site_settings', methods: ['GET', 'POST'], requirements: [
        'id' => '\d+',
        'tab' => 'main|ssl|php|compression|cache|security|redirects|errors|basic-auth|workers|connections|sftp',
    ])]
    public function settings(Request $request, string $id, string $tab): Response
    {
        $siteId = $this->safeNumericId($id);
        $loaded = $this->safeCall('GET', '/api/v1/sites/'.$siteId);
        if (!$loaded['ok'] || !\is_array($loaded['data']) || [] === $loaded['data']) {
            throw $this->createNotFoundException($loaded['error'] ?? 'Сайт не найден');
        }
        $site = $loaded['data'];

        if ('POST' === $request->getMethod()) {
            if (!$this->isCsrfTokenValid('site-settings', (string) $request->request->get('_token'))) {
                throw $this->createAccessDeniedException('Invalid CSRF token');
            }
            try {
                $this->handlePost($request, $siteId, $tab, $site);
                $this->addFlash('success', 'Настройки сохранены');
            } catch (CoreApiException $e) {
                $this->addFlash('error', $e->getMessage());
            }

            return $this->redirectToRoute('panel_site_settings', ['id' => $siteId, 'tab' => $tab]);
        }

        $extra = match ($tab) {
            'main' => [
                'presetOptions' => $this->options('/api/v1/presets', 'key', ['name', 'category']),
                'ownerOptions' => $this->isGranted('ROLE_ADMIN')
                    ? $this->options('/api/v1/users', 'id', ['username', 'email'], ['role' => 'user'])
                    : [],
            ],
            'ssl' => ['certificate' => $this->certificate($siteId)],
            'php' => $this->phpOptions(),
            'redirects' => ['redirects' => $this->listFromApi('/api/v1/sites/'.$siteId.'/redirects')],
            'basic-auth' => ['basicAuth' => $this->listFromApi('/api/v1/sites/'.$siteId.'/basic-auth')],
            'workers' => ['workers' => array_values(array_filter(
                $this->listFromApi('/api/v1/sites/'.$siteId.'/workers'),
                static fn (array $row): bool => isset($row['name']),
            ))],
            'connections' => ['connections' => $this->isGranted('ROLE_ADMIN')
                ? $this->listFromApi('/api/v1/services/connections')
                : []],
            default => [],
        };

        $features = $this->siteFeatures->load($siteId, $this->operator()?->coreToken);

        return $this->render('admin/site/settings/'.$tab.'.html.twig', [
            'active' => 'sites',
            'site' => $site,
            'siteId' => $siteId,
            'tab' => $tab,
            'tabLabel' => self::TABS[$tab],
            'nav' => self::NAV,
            'featureNames' => SiteFeatures::NAMES,
            'featureState' => $features['state'],
            'featureSettings' => $features['settings'],
            'featureSchemas' => SiteFeatures::SETTINGS,
            'featureDescriptions' => SiteFeatures::DESCRIPTIONS,
            // Ubuntu nginx has no ngx_brotli in the default build; show a
            // clear warning instead of letting the operator break the vhost.
            'brotliAvailable' => $this->brotliAvailable(),
        ] + $extra);
    }

    /** @param array<string, mixed> $site */
    private function handlePost(Request $request, int $siteId, string $tab, array $site): void
    {
        $token = $this->operator()?->coreToken;
        switch ($tab) {
            case 'main':
                if ('apply' === (string) $request->request->get('action')) {
                    $this->call('POST', '/api/v1/sites/'.$siteId.'/apply');

                    return;
                }
                $changed = [];
                $aliases = array_values(array_filter(array_map(
                    static fn (string $alias): string => DomainName::toAscii($alias),
                    array_map('trim', explode(',', (string) $request->request->get('aliases', ''))),
                )));
                $currentAliases = \is_array($site['aliases'] ?? null) ? array_values(array_map('strval', $site['aliases'])) : [];
                if ($aliases !== $currentAliases) {
                    $changed['aliases'] = $aliases;
                }
                foreach (['canonical_host', 'custom_index', 'preset_key'] as $field) {
                    if (!$request->request->has($field)) {
                        continue;
                    }
                    $value = trim((string) $request->request->get($field));
                    if ('canonical_host' === $field) {
                        $value = DomainName::toAscii($value);
                    }
                    if ($value !== (string) ($site[$field] ?? '')) {
                        $changed[$field] = $value;
                    }
                }
                if ($request->request->has('is_active')) {
                    $active = \in_array((string) $request->request->get('is_active'), ['1', 'true', 'on'], true);
                    if ($active !== !empty($site['is_active'])) {
                        $changed['is_active'] = $active;
                    }
                }
                if ($request->request->has('usage_retention_days')) {
                    $days = (int) $request->request->get('usage_retention_days');
                    if ($days !== (int) ($site['usage_retention_days'] ?? 0)) {
                        $changed['usage_retention_days'] = $days;
                    }
                }
                if ($this->isGranted('ROLE_ADMIN') && $request->request->has('owner_ids')) {
                    $owner = (int) $request->request->get('owner_ids');
                    $owners = \is_array($site['owner_ids'] ?? null) ? array_map('intval', $site['owner_ids']) : [];
                    if ($owner > 0 && ($owners[0] ?? 0) !== $owner) {
                        $changed['owner_ids'] = [$owner];
                    }
                }
                if ([] !== $changed) {
                    $this->call('PATCH', '/api/v1/sites/'.$siteId, $changed);
                }
                return;

            case 'ssl':
                if ('issue' === (string) $request->request->get('action')) {
                    $this->callLong('POST', '/api/v1/ssl/issue', ['site_id' => $siteId]);

                    return;
                }
                $changed = [];
                foreach (['https_enabled', 'https_redirect', 'http2'] as $field) {
                    if (!$request->request->has($field)) {
                        continue;
                    }
                    $value = \in_array((string) $request->request->get($field), ['1', 'true', 'on'], true);
                    if ($value !== !empty($site[$field])) {
                        $changed[$field] = $value;
                    }
                }
                if ([] !== $changed) {
                    $this->call('PATCH', '/api/v1/sites/'.$siteId, $changed);
                }
                return;

            case 'php':
                $changed = [];
                if ($request->request->has('php_version')) {
                    $version = trim((string) $request->request->get('php_version'));
                    if ($version !== (string) ($site['php_version'] ?? '')) {
                        $changed['php_version'] = $version;
                    }
                }
                if ($request->request->has('eol_confirmed')) {
                    $eol = \in_array((string) $request->request->get('eol_confirmed'), ['1', 'true', 'on'], true);
                    if ($eol !== !empty($site['eol_confirmed'])) {
                        $changed['eol_confirmed'] = $eol;
                    }
                }
                if ([] !== $changed) {
                    $this->call('PATCH', '/api/v1/sites/'.$siteId, $changed);
                }
                return;

            case 'compression':
                $enabled = \in_array((string) $request->request->get('compression'), ['1', 'true', 'on'], true);
                $features = ['gzip' => $enabled ? '1' : '0'];
                $settings = ['gzip' => ['level' => '6', 'min_length' => '256']];
                if ($this->brotliAvailable()) {
                    $features['brotli'] = $enabled ? '1' : '0';
                    $settings['brotli'] = ['quality' => '6'];
                }
                $this->siteFeatures->save($siteId, $token, $features, $settings);
                return;

            case 'cache':
                $enabled = \in_array((string) $request->request->get('cache'), ['1', 'true', 'on'], true);
                $expires = (string) $request->request->get('expires', '1d');
                if (!\in_array($expires, ['1d', '7d', '30d', '1y'], true)
                    && 1 !== preg_match('/^[1-9][0-9]*[smhdwMy]$/', $expires)) {
                    $expires = '1d';
                }
                $this->siteFeatures->save(
                    $siteId,
                    $token,
                    ['cache' => $enabled ? '1' : '0'],
                    ['cache' => ['expires' => $expires]],
                );
                return;

            case 'security':
            case 'redirects':
            case 'errors':
            case 'basic-auth':
                $this->siteFeatures->save(
                    $siteId,
                    $token,
                    $request->request->all('features'),
                    $request->request->all('settings'),
                );
                return;

            default:
                throw new \InvalidArgumentException('Unknown settings tab');
        }
    }

    /** @return array<string, mixed>|null */
    private function certificate(int $siteId): ?array
    {
        foreach ($this->listFromApi('/api/v1/ssl/certificates') as $cert) {
            if ((int) ($cert['site_id'] ?? 0) === $siteId) {
                return $cert;
            }
        }

        return null;
    }

    /** @return array{phpOptions: array<string, string>, phpEol: array<string, bool>} */
    private function phpOptions(): array
    {
        $flags = [];
        $options = $this->options('/api/v1/php/versions', 'version', 'version', ['installed' => true], $flags);

        return ['phpOptions' => $options, 'phpEol' => $flags];
    }

    /** @return array<int, array<string, mixed>> */
    private function listFromApi(string $path): array
    {
        $result = $this->safeCall('GET', $path);
        if (!$result['ok'] || !\is_array($result['data'])) {
            return [];
        }

        return array_values(array_filter($result['data'], static fn ($row): bool => \is_array($row)));
    }

    private function brotliAvailable(): bool
    {
        return [] !== glob('/etc/nginx/modules-enabled/*brotli*');
    }

    private function safeNumericId(string $id): int
    {
        if (!ctype_digit($id) || (int) $id < 1) {
            throw new BadRequestHttpException('Некорректный идентификатор');
        }

        return (int) $id;
    }
}
