<?php

declare(strict_types=1);

namespace App\Resource\Controller;

use App\Core\CoreApi;
use App\Core\DomainName;
use App\Core\Exception\CoreApiException;
use App\Core\OneTimeSecret;
use App\Resource\AbstractPanelController;
use App\Resource\ResourceRegistry;
use App\Resource\SiteFeatures;
use App\Resource\UsageChart;
use Symfony\Component\HttpFoundation\BinaryFileResponse;
use Symfony\Component\HttpFoundation\JsonResponse;
use Symfony\Component\HttpFoundation\RedirectResponse;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\HttpFoundation\ResponseHeaderBag;
use Symfony\Component\HttpKernel\Exception\BadRequestHttpException;
use Symfony\Component\Routing\Attribute\Route;

final class ResourceController extends AbstractPanelController
{
    public function __construct(
        CoreApi $core,
        private readonly ResourceRegistry $registry,
        private readonly OneTimeSecret $secrets,
        private readonly SiteFeatures $siteFeatures,
        private readonly UsageChart $usageChart,
    ) {
        parent::__construct($core);
    }

    #[Route('/r/{section}', name: 'panel_resource_list', methods: ['GET'])]
    public function list(Request $request, string $section): Response
    {
        $definition = $this->definition($section);
        if (null === $definition) {
            throw $this->createNotFoundException('Unknown section');
        }
        $this->denyIfAdminOnly($definition);
        $context = $this->contextParams($request);
        $needParent = $this->missingParent($definition, $context);
        $result = ['ok' => true, 'data' => []];
        if (null === $needParent) {
            $result = $this->safeCall('GET', $this->path($definition, $request));
        }
        $data = $result['data'];
        $items = [];
        if ($result['ok']) {
            if ($this->isList($data)) {
                $items = $data;
            } elseif ([] !== $data) {
                $items = [$data]; // key/value view (system/config, banned IPs)
            }
        }
        $columns = $definition['columns'] ?? [];
        if ([] === $columns && [] !== $items) {
            $columns = array_slice(array_keys($this->scalarRow($items[0])), 0, 7);
        }
        $page = $this->paginate($items, $request);
        // Disk usage walks every site tree through the root helper. Measuring
        // it synchronously made the site list wait for every card before the
        // first byte; sizes are now loaded by the page after it has rendered.
        $siteSizes = [];
        $siteOptions = $this->options('/api/v1/sites', 'id', 'domain');
        $userOptions = $this->options('/api/v1/users', 'id', 'username');
        $panelDomain = '';
        $sslOptions = [];
        if ('ssl' === $section) {
            $config = $this->safeCall('GET', '/api/v1/system/config');
            if ($config['ok'] && \is_array($config['data'])) {
                $panelDomain = DomainName::toUnicode(trim((string) ($config['data']['panel_domain'] ?? '')));
            }
            // Issuance picker: entries without a certificate come first,
            // uncertified panel first of all; sites are ordered newest first
            // inside each group.
            $certified = [];
            foreach ($items as $cert) {
                if (\is_array($cert) && 'active' === (string) ($cert['status'] ?? '') && isset($cert['site_id'])) {
                    $certified[(int) $cert['site_id']] = true;
                }
            }
            foreach ($this->listFromApi('/api/v1/sites') as $row) {
                if (!\is_array($row) || !isset($row['id'], $row['domain'])) {
                    continue;
                }
                $id = (int) $row['id'];
                $sslOptions[] = [
                    'kind' => 'site',
                    'value' => (string) $id,
                    'label' => DomainName::toUnicode((string) $row['domain']),
                    'hint' => 'Сайт',
                    'certified' => isset($certified[$id]),
                    'created_at' => (string) ($row['created_at'] ?? ''),
                    'id' => $id,
                    'disabled' => false,
                ];
            }
            if ($this->isGranted('ROLE_ADMIN')) {
                $sslOptions[] = [
                    'kind' => 'panel',
                    'value' => 'panel',
                    'label' => '' !== $panelDomain ? 'Домен панели: '.$panelDomain : 'Домен панели',
                    'hint' => '' === $panelDomain ? 'Сначала задайте домен панели в настройках' : '',
                    'certified' => isset($certified[0]),
                    'created_at' => '',
                    'id' => 0,
                    'disabled' => '' === $panelDomain,
                ];
            }
            usort($sslOptions, static function (array $a, array $b): int {
                if ($a['certified'] !== $b['certified']) {
                    return $a['certified'] ? 1 : -1;
                }
                $aPanel = 'panel' === $a['kind'];
                $bPanel = 'panel' === $b['kind'];
                if ($aPanel !== $bPanel) {
                    return $aPanel ? -1 : 1;
                }
                if ($aPanel) {
                    return 0;
                }
                $order = strcmp((string) $b['created_at'], (string) $a['created_at']);

                return 0 !== $order ? $order : ((int) $b['id'] <=> (int) $a['id']);
            });
        }
        $serviceJobs = 'services' === $section ? $this->serviceJobs() : [];
        $featureState = [];
        if ('features' === $section && null === $needParent) {
            foreach ($items as $row) {
                if (\is_array($row) && isset($row['feature'])) {
                    $featureState[(string) $row['feature']] = !empty($row['enabled']);
                }
            }
        }

        $secret = $this->secrets->take($request);
        // Creating sites is an administrative action unless the account is
        // explicitly allowed to; the button must reflect that.
        $canCreate = (bool) ($definition['create'] ?? false);
        if ($canCreate && ($definition['create_requires_admin'] ?? false) && !$this->isGranted('ROLE_ADMIN')) {
            $canCreate = 'sites' === $section && (bool) ($this->myQuotas()['can_create_sites'] ?? false);
        }
        // Sites are shown as cards with one clear way in: the site card opens
        // its detail page. PHP versions and CLI tools have their own admin
        // views because a table cannot express install/module state.
        $template = match ($section) {
            'sites' => 'admin/site/list.html.twig',
            'php' => 'admin/php/list.html.twig',
            'tools' => 'admin/tools/list.html.twig',
            default => 'admin/resource/list.html.twig',
        };
        $backupsActive = 'backups' === $section && [] !== array_filter(
            $items,
            static fn ($row): bool => \is_array($row) && \in_array((string) ($row['status'] ?? ''), ['queued', 'running'], true),
        );
        $response = $this->render($template, [
            'active' => $section,
            'section' => $section,
            'definition' => $definition,
            'items' => $page['items'],
            'total' => $page['total'],
            'q' => $page['q'],
            'sort' => $page['sort'],
            'dir' => $page['dir'],
            'limit' => $page['limit'],
            'offset' => $page['offset'],
            'query' => $page['query'],
            'columns' => $columns,
            'error' => $result['ok'] ? null : $result['error'],
            'needParent' => $needParent,
            'site' => $request->query->get('site'),
            'user' => $request->query->get('user'),
            'db' => $request->query->get('db'),
            'current_item_id' => $request->query->get('site', $request->query->get('user', $request->query->get('db', ''))),
            'siteOptions' => $siteOptions,
            'panelDomain' => $panelDomain,
            'sslOptions' => $sslOptions,
            'userOptions' => $userOptions,
            // Foreign keys are shown as names, not raw numeric ids.
            'labels' => [
                'user_id' => $userOptions, 'owner_id' => $userOptions,
                'owner_ids' => $userOptions, 'site_id' => $siteOptions,
                'site_ids' => $siteOptions,
            ],
            'dbOptions' => $this->options('/api/v1/databases', 'id', ['name', 'engine']),
            'policyOptions' => $this->options('/api/v1/backups/policies', 'id', 'name'),
            'serviceJobs' => $serviceJobs,
            'serviceJobsActive' => $this->hasActiveServiceJob($serviceJobs),
            'phpJobs' => 'php' === $section ? $this->phpJobs() : [],
            'toolJobs' => 'tools' === $section ? $this->toolJobs() : [],
            'featureNames' => SiteFeatures::NAMES,
            'featureState' => $featureState,
            'oneTimeSecret' => $secret,
            'canCreate' => $canCreate,
            'siteSizes' => $siteSizes,
            'quotas' => 'sites' === $section ? $this->myQuotas() : [],
            'backupsActive' => $backupsActive,
        ]);
        // The plaintext credential never touches panel_sessions: it lives in
        // one short-lived cookie and is expired on this very response.
        if (null !== $secret) {
            $this->secrets->clear($response);
        }

        return $response;
    }

    /**
     * One site, everything about it in one place: bindings, features,
     * redirects, Basic Auth and backups. Details never live in list filters.
     */
    #[Route('/r/sites/{id}', name: 'panel_site_detail', methods: ['GET'], requirements: ['id' => '\d+'])]
    public function detail(Request $request, string $id): Response
    {
        $definition = $this->definition('sites');
        if (null === $definition) {
            throw $this->createNotFoundException('Unknown section');
        }
        $this->denyIfAdminOnly($definition);
        $siteId = $this->safeNumericId($id);
        $loaded = $this->safeCall('GET', '/api/v1/sites/'.$siteId);
        if (!$loaded['ok'] || !\is_array($loaded['data']) || [] === $loaded['data']) {
            throw $this->createNotFoundException($loaded['error'] ?? 'Сайт не найден');
        }

        $bound = $this->safeCall('GET', '/api/v1/sites/'.$siteId.'/databases');
        $boundIds = $bound['ok'] && \is_array($bound['data']) ? array_map('intval', $bound['data']) : [];
        $databasesResult = $this->safeCall('GET', '/api/v1/databases');
        $databaseRows = $databasesResult['ok'] && \is_array($databasesResult['data']) ? $databasesResult['data'] : [];
        $databases = [];
        foreach ($databaseRows as $row) {
            if (\is_array($row) && isset($row['id'])) {
                $databases[(int) $row['id']] = $row;
            }
        }

        $features = $this->siteFeatures->load($siteId, $this->operator()?->coreToken);
        $featureState = $features['state'];
        $featureSettings = $features['settings'];

        $list = fn (string $path): array => $this->listFromApi($path);
        $redirects = $list('/api/v1/sites/'.$siteId.'/redirects');
        $basicAuth = $list('/api/v1/sites/'.$siteId.'/basic-auth');
        try {
            $usageData = $this->call('GET', '/api/v1/sites/'.$siteId.'/usage', null, 60);
            $usageResult = ['ok' => true, 'data' => $usageData];
        } catch (CoreApiException $e) {
            $usageResult = ['ok' => false, 'error' => $e->getMessage(), 'data' => []];
        }
        $usage = $usageResult['ok'] && \is_array($usageResult['data']) ? $usageResult['data'] : [];

        $cronJobs = array_values(array_filter(
            $list('/api/v1/cron'),
            static fn (array $row): bool => (int) ($row['site_id'] ?? 0) === $siteId,
        ));
        $certificate = null;
        foreach ($list('/api/v1/ssl/certificates') as $cert) {
            $certSite = (int) ($cert['site_id'] ?? 0);
            if ($certSite === $siteId) {
                $certificate = $cert;
                break;
            }
        }
        $logAccessPath = '/var/log/nginx/'.(string) ($loaded['data']['name'] ?? '').'.access.log';
        $logErrorPath = '/var/log/nginx/'.(string) ($loaded['data']['name'] ?? '').'.error.log';

        $policiesResult = $this->safeCall('GET', '/api/v1/backups/policies');
        $policyIds = [];
        foreach ($policiesResult['ok'] && \is_array($policiesResult['data']) ? $policiesResult['data'] : [] as $policy) {
            if (!\is_array($policy) || !isset($policy['id'])) {
                continue;
            }
            $siteIds = $policy['site_ids'] ?? [];
            if (!\is_array($siteIds)) {
                $siteIds = array_filter(array_map('trim', explode(',', (string) $siteIds)));
            }
            if (\in_array($siteId, array_map('intval', $siteIds), true)) {
                $policyIds[] = (int) $policy['id'];
            }
        }
        $backups = [];
        $backupsResult = $this->safeCall('GET', '/api/v1/backups');
        foreach ($backupsResult['ok'] && \is_array($backupsResult['data']) ? $backupsResult['data'] : [] as $backup) {
            if (!\is_array($backup)) {
                continue;
            }
            $targetType = (string) ($backup['target_type'] ?? '');
            $targetId = (int) ($backup['target_id'] ?? 0);
            if ('site' === $targetType) {
                if ($targetId === $siteId) {
                    $backups[] = $backup;
                }
            } elseif ('database' === $targetType) {
                if (\in_array($targetId, $boundIds, true)) {
                    $backups[] = $backup;
                }
            } elseif (\in_array((int) ($backup['policy_id'] ?? 0), $policyIds, true)) {
                // Legacy combined archives have no target metadata.
                $backups[] = $backup;
            }
        }

        $backupStats = [
            'count' => \count($backups),
            'last_at' => '',
            'last_size' => 0,
            'total_bytes' => 0,
        ];
        foreach ($backups as $backup) {
            $backupStats['total_bytes'] += (int) ($backup['size_bytes'] ?? 0);
            $created = (string) ($backup['created_at'] ?? '');
            if ('' !== $created && $created > $backupStats['last_at']) {
                $backupStats['last_at'] = $created;
                $backupStats['last_size'] = (int) ($backup['size_bytes'] ?? 0);
            }
        }

        $secret = $this->secrets->take($request);
        $workersResult = $this->safeCall('GET', '/api/v1/sites/'.$siteId.'/workers');
        $workers = $workersResult['ok'] && \is_array($workersResult['data'])
            ? array_values(array_filter($workersResult['data'], static fn ($row): bool => \is_array($row) && isset($row['name'])))
            : [];

        // Request latency block: chart series plus the slowest paths for the
        // selected window (1h/24h/7d/30d).
        $usageWindows = ['1h' => '1 час', '24h' => '24 часа', '7d' => '7 дней', '30d' => '30 дней'];
        $usageWindow = (string) $request->query->get('usage_window', '24h');
        if (!isset($usageWindows[$usageWindow])) {
            $usageWindow = '24h';
        }
        $seriesResult = $this->safeCall('GET', '/api/v1/sites/'.$siteId.'/usage/series?window='.$usageWindow);
        $seriesData = $seriesResult['ok'] && \is_array($seriesResult['data']) ? $seriesResult['data'] : [];
        $usagePoints = \is_array($seriesData['points'] ?? null) ? $seriesData['points'] : [];
        $usageSummary = \is_array($seriesData['summary'] ?? null) ? $seriesData['summary'] : [];
        $usageSummaryPrev = \is_array($seriesData['summary_prev'] ?? null) ? $seriesData['summary_prev'] : [];
        $pathsResult = $this->safeCall('GET', '/api/v1/sites/'.$siteId.'/usage/paths?window='.$usageWindow.'&limit=10');
        $usagePaths = $pathsResult['ok'] && \is_array($pathsResult['data']['paths'] ?? null) ? $pathsResult['data']['paths'] : [];
        $usageChart = $this->usageChart->build($usagePoints, $usageWindow, 600, 100);
        $usageTrends = [
            'avg' => $this->usageChart->trend($usageSummary['avg_ms'] ?? 0, $usageSummaryPrev['avg_ms'] ?? 0),
            'p95' => $this->usageChart->trend($usageSummary['p95_ms'] ?? 0, $usageSummaryPrev['p95_ms'] ?? 0),
            'max' => $this->usageChart->trend($usageSummary['max_ms'] ?? 0, $usageSummaryPrev['max_ms'] ?? 0),
            'requests' => $this->usageChart->trend($usageSummary['requests'] ?? 0, $usageSummaryPrev['requests'] ?? 0),
            '5xx' => $this->usageChart->trend($usageSummary['errors_5xx'] ?? 0, $usageSummaryPrev['errors_5xx'] ?? 0),
        ];

        $response = $this->render('admin/site/detail.html.twig', [
            'active' => 'sites',
            'site' => $loaded['data'],
            'siteId' => $siteId,
            'boundDbIds' => $boundIds,
            'boundDbSet' => array_fill_keys(array_map('strval', $boundIds), true),
            'databases' => $databases,
            'dbOptions' => $this->options('/api/v1/databases', 'id', ['name', 'engine']),
            'userOptions' => $this->options('/api/v1/users', 'id', 'username'),
            'featureNames' => SiteFeatures::NAMES,
            'featureState' => $featureState,
            'featureSettings' => $featureSettings,
            'featureSchemas' => SiteFeatures::SETTINGS,
            'featureDescriptions' => SiteFeatures::DESCRIPTIONS,
            // Ubuntu nginx has no ngx_brotli in the default build; show a
            // clear warning instead of letting the operator break the vhost.
            'brotliAvailable' => [] !== glob('/etc/nginx/modules-enabled/*brotli*'),
            'redirects' => $redirects,
            'basicAuth' => $basicAuth,
            'cronJobs' => $cronJobs,
            'certificate' => $certificate,
            'logAccessPath' => $logAccessPath,
            'logErrorPath' => $logErrorPath,
            'usage' => $usage,
            'dbBytes' => max(0, (int) ($usage['total_bytes'] ?? 0) - (int) ($usage['site_bytes'] ?? 0)),
            'backups' => array_slice($backups, 0, 5),
            'backupStats' => $backupStats,
            'workers' => $workers,
            'usageWindow' => $usageWindow,
            'usageWindows' => $usageWindows,
            'usageSummary' => $usageSummary,
            'usageSummaryPrev' => $usageSummaryPrev,
            'usageTrends' => $usageTrends,
            'usageChart' => $usageChart,
            'usagePaths' => $usagePaths,
            'error' => $loaded['ok'] ? null : $loaded['error'],
            'oneTimeSecret' => $secret,
        ]);
        if (null !== $secret) {
            $this->secrets->clear($response);
        }

        return $response;
    }

    /** Total disk usage of one site, fetched asynchronously by the site list. */
    #[Route('/r/sites/{id}/usage-size', name: 'panel_site_usage_size', methods: ['GET'], requirements: ['id' => '\d+'])]
    public function usageSize(string $id): JsonResponse
    {
        $siteId = $this->safeNumericId($id);
        try {
            $usage = $this->call('GET', '/api/v1/sites/'.$siteId.'/usage', null, 60);
        } catch (CoreApiException $e) {
            $status = $e->getCode() >= 400 && $e->getCode() < 600 ? $e->getCode() : 502;

            return new JsonResponse(['ok' => false, 'error' => $e->getMessage()], $status);
        }

        return new JsonResponse(['ok' => true, 'bytes' => max(0, (int) ($usage['total_bytes'] ?? 0))]);
    }

    /** Access/error log tail for one site (FastPanel-style "Журналы"). */
    #[Route('/r/sites/{id}/logs', name: 'panel_site_logs', methods: ['GET'], requirements: ['id' => '\d+'])]
    public function logs(Request $request, string $id): Response
    {
        $siteId = $this->safeNumericId($id);
        $loaded = $this->safeCall('GET', '/api/v1/sites/'.$siteId);
        if (!$loaded['ok'] || !\is_array($loaded['data']) || [] === $loaded['data']) {
            throw $this->createNotFoundException($loaded['error'] ?? 'Сайт не найден');
        }
        $file = 'error' === $request->query->get('file') ? 'error' : 'access';
        $result = $this->safeCall('GET', '/api/v1/sites/'.$siteId.'/logs?file='.$file.'&lines=300');
        $payload = $result['ok'] && \is_array($result['data']) ? $result['data'] : [];

        return $this->render('admin/site/logs.html.twig', [
            'active' => 'sites',
            'site' => $loaded['data'],
            'siteId' => $siteId,
            'file' => $file,
            'lines' => \is_array($payload['lines'] ?? null) ? $payload['lines'] : [],
            'path' => (string) ($payload['path'] ?? ''),
            'error' => $result['ok'] ? null : $result['error'],
        ]);
    }

    /** Per-site log rotation policy: frequency, retention and size ceiling. */
    #[Route('/r/sites/{id}/logs/settings', name: 'panel_site_logs_settings', methods: ['POST'], requirements: ['id' => '\d+'])]
    public function saveLogSettings(Request $request, string $id): Response
    {
        // Rotation protects the server's disk, so it stays an operator setting.
        if (!$this->isGranted('ROLE_ADMIN')) {
            throw $this->createAccessDeniedException('Настройки журналов доступны только администратору');
        }
        $this->requireCsrf($request, 'resource');
        $siteId = $this->safeNumericId($id);
        $file = 'error' === $request->request->get('file') ? 'error' : 'access';
        try {
            $this->call('PUT', '/api/v1/sites/'.$siteId.'/log-settings', [
                'rotate' => (string) $request->request->get('log_rotate', 'daily'),
                'keep' => (int) $request->request->get('log_keep', 5),
                'max_mb' => (int) $request->request->get('log_max_mb', 100),
            ]);
            $this->addFlash('success', 'Настройки журналов сохранены');
        } catch (CoreApiException $e) {
            $this->addFlash('error', 'Не удалось сохранить настройки журналов: '.$e->getMessage());
        }

        return $this->redirectToRoute('panel_site_logs', ['id' => $siteId, 'file' => $file]);
    }

    #[Route('/r/{section}/new', name: 'panel_resource_new', methods: ['GET', 'POST'])]
    public function create(Request $request, string $section): Response
    {
        $definition = $this->definition($section);
        if (null === $definition || !($definition['create'] ?? false)) {
            throw $this->createNotFoundException('Section does not support creation');
        }
        $this->denyIfAdminOnly($definition);
        // Creation itself is gated the same way as the button in the list.
        if (($definition['create_requires_admin'] ?? false) && !$this->isGranted('ROLE_ADMIN')
            && !('sites' === $section && (bool) ($this->myQuotas()['can_create_sites'] ?? false))) {
            throw $this->createAccessDeniedException('Создание в этом разделе доступно только администратору');
        }
        $this->requireCsrf($request, 'resource');
        $context = $this->contextParams($request);
        if (null !== $needParent = $this->missingParent($definition, $context)) {
            return $this->redirectToRoute('panel_resource_list', ['section' => $needParent]);
        }
        $definition = $this->visibleFields($definition);
        $definition = $this->withOptions($definition);

        $values = [];
        foreach ($definition['fields'] ?? [] as $field) {
            $values[$field['name']] = match ($field['type'] ?? 'text') {
                'checkbox' => false,
                'multi', 'owner' => [],
                default => '',
            };
        }
        if ('databases' === $section) {
            $values['engine'] = 'postgresql';
        }
        if ('db-users' === $section) {
            $values['privileges'] = 'all';
        }
        if ('sites' === $section) {
            $values['custom_index'] = 'index.php';
            $values['is_active'] = true;
        }
        if ('users' === $section) {
            $values['role'] = 'user';
            $values['is_active'] = true;
            $values['limit_sites'] = 1;
            $values['limit_databases'] = 1;
            $values['limit_sftp'] = 1;
        }
        if ('policies' === $section) {
            $values['schedule'] = '0 4 * * *';
            $values['retention'] = 7;
            $values['compression_level'] = 3;
        }
        $error = null;
        if ('POST' === $request->getMethod()) {
            $values = $this->formValues($request, $definition);
            $values = $this->postProcess($section, $values);
            try {
                $created = $this->call('POST', $this->path($definition, $request), $values);
                $this->addFlash('success', 'Запись создана');
                if ('sites' === $section) {
                    $this->addFlash('paths', $this->sitePathsFlash($created));
                }
                if ('databases' === $section && isset($created['id'])) {
                    // The database already exists; a failed site binding must
                    // not be reported as "creation failed". Keep the object
                    // and surface the binding problem separately.
                    try {
                        $siteId = (int) ($values['site_id'] ?? 0);
                        $this->syncDatabaseSites((int) $created['id'], $siteId > 0 ? [$siteId] : []);
                    } catch (CoreApiException $e) {
                        $this->addFlash('error', 'База создана, но привязка к сайту не удалась: '.$e->getMessage());
                    }
                }
                $redirect = $this->redirectToRoute('panel_resource_list', ['section' => $section] + $context);
                if (null !== $secret = $this->createdSecret($section, $created, $request)) {
                    $this->secrets->set($redirect, $secret);
                }

                return $redirect;
            } catch (CoreApiException $e) {
                $error = $e->getMessage();
            }
        }

        return $this->render('admin/resource/form.html.twig', [
            'active' => $section,
            'section' => $section,
            'definition' => $definition,
            'values' => $values,
            'itemId' => null,
            'error' => $error,
            'policyMeta' => 'policies' === $section ? $this->policyFormMeta() : [],
        ] + $context);
    }

    #[Route('/r/{section}/{id}/edit', name: 'panel_resource_edit', methods: ['GET', 'POST'])]
    public function edit(Request $request, string $section, string $id): Response
    {
        $definition = $this->definition($section);
        if (null === $definition) {
            throw $this->createNotFoundException('Unknown section');
        }
        $this->denyIfAdminOnly($definition);
        // Site editing lives in the dedicated tabbed settings page.
        if ('sites' === $section && ctype_digit($id)) {
            return $this->redirectToRoute('panel_site_settings', ['id' => $id, 'tab' => 'main']);
        }
        $this->requireCsrf($request, 'resource');
        $context = $this->contextParams($request);
        if (null !== $needParent = $this->missingParent($definition, $context)) {
            return $this->redirectToRoute('panel_resource_list', ['section' => $needParent]);
        }
        $definition = $this->visibleFields($definition);
        $definition = $this->withOptions($definition);

        $itemPath = $this->itemPath($definition, $request, $id);
        $loaded = $this->safeCall('GET', $itemPath);
        if (!$loaded['ok'] && !($definition['object'] ?? false)) {
            throw $this->createNotFoundException($loaded['error'] ?? 'Record not found');
        }
        $values = $this->normalizeValues($definition, $this->scalarRow($loaded['data']));
        if ('databases' === $section) {
            $boundSites = \is_array($loaded['data']['site_ids'] ?? null) ? array_values(array_map('intval', $loaded['data']['site_ids'])) : [];
            $values['site_id'] = $boundSites[0] ?? '';
        }
        // Breadcrumbs must show a human-readable title, not the route ID.
        $labelField = $definition['label'] ?? 'name';
        $itemLabel = (string) ($values[$labelField] ?? ($values['domain'] ?? ($values['username'] ?? ($values['name'] ?? $id))));
        $error = null;
        // Service ports must not collide with the panel, the remote API, SSH
        // or another service. Show occupied ports next to the field.
        $reservedPorts = [];
        if ('services' === $section) {
            $reservedPorts = $this->reservedPorts($id, (int) ($values['port'] ?? 0));
            $labels = [];
            foreach ($reservedPorts as $port => $label) {
                $labels[] = $port.' ('.$label.')';
            }
            foreach ($definition['fields'] as &$field) {
                if ('port' === $field['name']) {
                    $field['hint'] = \trim(($field['hint'] ?? '').' Занятые порты: '.implode(', ', $labels));
                }
            }
            unset($field);
        }
        if ('POST' === $request->getMethod()) {
            $posted = $this->formValues($request, $definition);
            // Identity fields (e.g. a site's domain) are fixed at creation,
            // and create-only fields (the initial index.php content) are not
            // part of the edit form. Drop forged values too, so a crafted POST
            // cannot rename a live site or overwrite its entry point.
            foreach ($definition['fields'] ?? [] as $field) {
                if (!empty($field['immutable']) || !empty($field['create_only'])) {
                    unset($posted[$field['name']]);
                }
            }
            if ('services' === $section && isset($posted['port']) && isset($reservedPorts[(int) $posted['port']])) {
                $port = (int) $posted['port'];
                $values['port'] = $port; // keep the rejected value visible
                $error = \sprintf('Порт %d уже занят: %s. Выберите другой порт.', $port, $reservedPorts[$port]);
                $posted = [];
            }
            // PATCH must contain only changed fields: re-sending an unchanged
            // database name would make the core call `ALTER DATABASE ... RENAME`
            // with the same name and fail.
            $desiredSiteIds = null;
            if ('databases' === $section) {
                if (\array_key_exists('site_id', $posted)) {
                    $siteId = (int) $posted['site_id'];
                    $desiredSiteIds = $siteId > 0 ? [$siteId] : [];
                }
                unset($posted['site_id']);
            }
            $changed = [];
            foreach ($posted as $key => $value) {
                // An empty password in an edit form means "keep the current
                // one" - never send it to the API, where it would fail the
                // minimum length check.
                if ('password' === $key && '' === $value) {
                    continue;
                }
                $current = $values[$key] ?? null;
                if (\is_array($value)) {
                    if ($value !== $current) {
                        $changed[$key] = $value;
                    }
                } elseif (('' !== $value || 'ssh_public_key' === $key
                    || ('sftp' === $section && 'public_key' === $key)) && (string) $value !== (string) $current) {
                    $changed[$key] = $value;
                }
            }
            if (null === $error) {
                try {
                    if ([] !== $changed) {
                        $this->call('PATCH', $itemPath, $changed);
                    }
                    if ('databases' === $section && null !== $desiredSiteIds) {
                        $this->syncDatabaseSites($this->safeNumericId($id), $desiredSiteIds);
                    }
                    $this->addFlash('success', 'Изменения сохранены');

                    return $this->redirectToRoute('panel_resource_list', ['section' => $section] + $context);
                } catch (CoreApiException $e) {
                    $error = $e->getMessage();
                }
            }
        }

        return $this->render('admin/resource/form.html.twig', [
            'active' => $section,
            'section' => $section,
            'definition' => $definition,
            'values' => $values,
            'itemId' => $id,
            'itemLabel' => $itemLabel,
            'error' => $error,
            'policyMeta' => 'policies' === $section ? $this->policyFormMeta() : [],
        ] + $context);
    }

    #[Route('/r/{section}/{id}/delete', name: 'panel_resource_delete', methods: ['POST'])]
    public function delete(Request $request, string $section, string $id): Response
    {
        $definition = $this->definition($section);
        if (null === $definition || !($definition['delete'] ?? false)) {
            throw $this->createNotFoundException('Section does not support deletion');
        }
        $this->denyIfAdminOnly($definition);
        $this->requireCsrf($request, 'delete');
        try {
            $this->call('DELETE', $this->itemPath($definition, $request, $id));
            $this->addFlash('success', 'Запись удалена');
        } catch (CoreApiException $e) {
            $this->addFlash('error', $e->getMessage());
        }

        return $this->redirectToRoute('panel_resource_list', ['section' => $section] + $this->contextParams($request));
    }

    #[Route('/r/{section}/{id}/{action}', name: 'panel_resource_action', methods: ['POST'])]
    public function action(Request $request, string $section, string $id, string $action): Response
    {
        $definition = $this->definition($section);
        if (null === $definition) {
            throw $this->createNotFoundException('Unknown section');
        }
        $this->denyIfAdminOnly($definition);
        $this->requireCsrf($request, 'action');
        $context = $this->contextParams($request);
        $secret = null;
        try {
            if ('sites' === $section && 'apply' === $action) {
                $this->call('POST', '/api/v1/sites/'.$this->safeNumericId($id).'/apply');
                $this->addFlash('success', 'Конфигурация сайта пересобрана и применена');
            } elseif ('sites' === $section && 'databases' === $action) {
                $ids = array_values(array_unique(array_filter(array_map('intval', $request->request->all('db_ids')))));
                $this->call('PUT', '/api/v1/sites/'.$this->safeNumericId($id).'/databases', $ids);
                $this->addFlash('success', 'Привязка баз данных сохранена');
            } elseif ('sites' === $section && 'ssl' === $action) {
                $this->issueCertificate($this->safeNumericId($id));
            } elseif ('sites' === $section && 'backup' === $action) {
                $this->quickBackup($this->safeNumericId($id));
            } elseif ('sites' === $section && 'maintenance' === $action) {
                $this->toggleMaintenance($this->safeNumericId($id));
            } elseif ('ssl' === $section && 'issue' === $action) {
                $target = (string) $request->request->get('site_id', '');
                $this->issueCertificate('panel' === $target ? 0 : $this->safeNumericId($target));
            } elseif ('ssl' === $section && 'renew' === $action) {
                $this->callLong('POST', '/api/v1/ssl/renew', ['dry_run' => false]);
                $this->addFlash('success', 'Сертификаты проверены и обновлены');
            } elseif ('ssl' === $section && 'revoke' === $action) {
                $this->callLong('POST', '/api/v1/ssl/revoke', ['id' => $this->safeNumericId($id)]);
                $this->addFlash('success', 'Сертификат отозван');
            } elseif ('backups' === $section && 'panel' === $action) {
                // Panel state contains every user's data: only the main admin
                // may take a snapshot, even though the archive list is shared.
                if (!$this->isGranted('ROLE_ADMIN')) {
                    $this->addFlash('error', 'Снимок панели доступен только администратору');
                } else {
                    $this->call('POST', '/api/v1/system/backups');
                    $this->addFlash('success', 'Снимок панели поставлен в очередь');
                }
            } elseif (('policies' === $section || 'backups' === $section) && 'run' === $action) {
                $policyId = 'policies' === $section
                    ? $id
                    : (string) $request->request->get('policy_id', $id);
                $this->call('POST', '/api/v1/backups/run', ['policy_id' => $this->safeNumericId($policyId)]);
                $this->addFlash('success', 'Бэкап поставлен в очередь');
            } elseif ('backups' === $section && 'restore' === $action) {
                $this->call('POST', '/api/v1/backups/restore', ['backup_id' => $this->safeNumericId($id)]);
                $this->addFlash('success', 'Восстановление поставлено в очередь');
            } elseif ('backups' === $section && 'remove' === $action) {
                // `/backups/{id}/delete` is claimed by the generic delete route,
                // so archive removal uses its own action name.
                $this->call('DELETE', '/api/v1/backups/archive/'.$this->safeNumericId($id));
                $this->addFlash('success', 'Архив удалён');
            } elseif ('features' === $section && 'save' === $action) {
                $this->saveFeatures($this->safeNumericId((string) ($context['site'] ?? $id)), $request);
            } elseif ('presets' === $section && 'clone' === $action) {
                $dup = $this->call('POST', '/api/v1/presets/'.$this->safeNumericId($id).'/duplicate');
                $this->addFlash('success', 'Шаблон склонирован: '.($dup['key'] ?? '').'. Теперь его можно редактировать.');
            } elseif ('presets' === $section && 'restore' === $action) {
                $result = $this->call('POST', '/api/v1/presets/restore-defaults');
                $this->addFlash('success', 'Системные шаблоны восстановлены (изменено: '.(int) ($result['restored'] ?? 0).')');
            } elseif ('sftp' === $section && 'reset-password' === $action) {
                $reset = $this->call('POST', '/api/v1/sftp/'.$this->safeNumericId($id).'/reset-password');
                $secret = [
                    'title' => 'Пароль FTP-доступа сброшен',
                    'rows' => [
                        'Логин' => (string) ($reset['username'] ?? ''),
                        'Новый пароль (показывается один раз)' => (string) ($reset['password'] ?? ''),
                        'Сервер' => $request->getHost(),
                        'Порт' => '22',
                        'Каталог при входе' => (string) ($reset['home'] ?? ''),
                    ],
                ];
                $this->addFlash('success', 'Пароль обновлён');
            } elseif ('tools' === $section) {
                $this->toolAction($id, $action);
            } elseif ('services' === $section) {
                $this->serviceAction($id, $action);
            } elseif (isset($definition['row_toggle']) && \is_array($definition['row_toggle'])
                && \in_array($action, ['enable', 'disable'], true)) {
                // Row-level on/off switch (PHP versions): one PATCH of the
                // registry-declared boolean field, no edit form.
                $toggle = $definition['row_toggle'];
                $this->call('PATCH', $this->itemPath($definition, $request, $id), [$toggle['field'] => 'enable' === $action]);
                $this->addFlash('success', 'enable' === $action
                    ? (string) ($toggle['on'] ?? 'Включено').': '.$id
                    : (string) ($toggle['off'] ?? 'Отключено').': '.$id);
            } else {
                $this->addFlash('error', 'Неизвестное действие');
            }
        } catch (CoreApiException $e) {
            $this->addFlash('error', $e->getMessage());
        }

        // Actions started from the site page must land back on that page.
        $siteActions = ['sites' => ['apply', 'ssl', 'databases', 'backup', 'maintenance'], 'features' => ['save']];
        $siteId = 0;
        if (isset($siteActions[$section]) && \in_array($action, $siteActions[$section], true)) {
            $siteId = 'features' === $section
                ? (int) ($context['site'] ?? 0)
                : (ctype_digit($id) ? (int) $id : 0);
        }
        $redirect = $siteId > 0
            ? $this->redirectToRoute('panel_site_detail', ['id' => $siteId])
            : $this->redirectToRoute('panel_resource_list', ['section' => $section] + $context);
        if (null !== $secret) {
            $this->secrets->set($redirect, $secret);
        }

        return $redirect;
    }

    /** Streams a finished archive from the core to the operator's browser. */
    #[Route('/r/backups/{id}/download', name: 'panel_backup_download', methods: ['GET'], requirements: ['id' => '\d+'])]
    public function backupDownload(string $id): Response
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $backupID = (int) $id;
        $tmp = tempnam(sys_get_temp_dir(), 'b200-backup-');
        if (false === $tmp) {
            $this->addFlash('error', 'Не удалось подготовить файл для скачивания.');

            return $this->redirectToRoute('panel_resource_list', ['section' => 'backups']);
        }
        try {
            $this->core->downloadToFile('/api/v1/backups/archive/'.$backupID.'/download', $tmp, $this->operator()?->coreToken);
        } catch (CoreApiException $e) {
            @unlink($tmp);
            $this->addFlash('error', 'Не удалось скачать архив: '.$e->getMessage());

            return $this->redirectToRoute('panel_resource_list', ['section' => 'backups']);
        }
        $name = 'backup-'.$backupID.'.tar.gz';
        $result = $this->safeCall('GET', '/api/v1/backups');
        if ($result['ok'] && \is_array($result['data'])) {
            foreach ($result['data'] as $row) {
                if (!\is_array($row) || (int) ($row['id'] ?? 0) !== $backupID) {
                    continue;
                }
                $slug = preg_replace('/[^A-Za-z0-9._-]+/', '-', (string) ($row['name'] ?? 'backup'));
                $date = preg_replace('/[^0-9]/', '', (string) ($row['created_at'] ?? ''));
                $name = ($slug ?: 'backup').'-'.($date ?: (string) $backupID).'.tar.gz';
                break;
            }
        }
        $response = new BinaryFileResponse($tmp);
        $response->setContentDisposition(ResponseHeaderBag::DISPOSITION_ATTACHMENT, $name);
        $response->headers->set('Content-Type', 'application/octet-stream');
        $response->deleteFileAfterSend(true);

        return $response;
    }

    /** AJAX feed for the in-place job badge (no full page reload). */
    #[Route('/r/jobs/live', name: 'panel_jobs_live', methods: ['GET'])]
    public function jobsLive(Request $request): JsonResponse
    {
        $ids = array_values(array_filter(array_map('intval', explode(',', (string) $request->query->get('ids', '')))));
        $result = $this->safeCall('GET', '/api/v1/jobs?limit=50');
        $rows = $result['ok'] && \is_array($result['data']) ? $result['data'] : [];
        $out = [];
        foreach ($rows as $job) {
            if (!\is_array($job)) {
                continue;
            }
            $jobId = (int) ($job['id'] ?? 0);
            if ([] !== $ids && !\in_array($jobId, $ids, true)) {
                continue;
            }
            $payload = json_decode((string) ($job['payload'] ?? '{}'), true);
            $out[] = [
                'id' => $jobId,
                'name' => \is_array($payload) ? (string) ($payload['name'] ?? '') : '',
                'status' => (string) ($job['status'] ?? ''),
                'progress' => (string) ($job['progress'] ?? ''),
                'error' => (string) ($job['error'] ?? ''),
            ];
        }

        return new JsonResponse(['ok' => $result['ok'], 'jobs' => $out], $result['ok'] ? 200 : 502);
    }

    /** @param array<string, mixed> $definition */
    private function definition(string $section): ?array
    {
        $definition = $this->registry->get($section);
        if (null !== $definition && ($definition['admin_only'] ?? false) && !$this->isGranted('ROLE_ADMIN')) {
            // Hide rather than 403: clients must not learn system sections.
            return null;
        }

        return $definition;
    }

    /** @param array<string, mixed> $definition */
    private function denyIfAdminOnly(array $definition): void
    {
        if (($definition['admin_only'] ?? false) && !$this->isGranted('ROLE_ADMIN')) {
            throw $this->createAccessDeniedException();
        }
    }

    private function requireCsrf(Request $request, string $intent): void
    {
        if ('POST' !== $request->getMethod()) {
            return;
        }
        if (!$this->isCsrfTokenValid($intent, (string) $request->request->get('_token'))) {
            throw $this->createAccessDeniedException('Invalid CSRF token');
        }
    }

    /** @return array<string, string> */
    private function contextParams(Request $request): array
    {
        $out = [];
        foreach (['site', 'user', 'db'] as $key) {
            $value = (string) $request->query->get($key, $request->request->get($key, ''));
            if ('' !== $value) {
                $out[$key] = $value;
            }
        }

        return $out;
    }

    /**
     * Child screens are meaningless without their parent. Return the section
     * to redirect to, or null when the context is complete.
     *
     * @param array<string, mixed> $definition
     * @param array<string, string> $context
     */
    private function missingParent(array $definition, array $context): ?string
    {
        $map = ['site' => 'sites', 'user' => 'users', 'database' => 'databases'];
        $parent = (string) ($definition['parent'] ?? '');
        if ('' === $parent || !isset($map[$parent])) {
            return null;
        }

        // Child screens use short query keys: site, user, db. The definition
        // calls the database parent "database", so map it to the "db" context
        // key instead of treating a valid ?db=... page as parentless.
        $contextKey = 'database' === $parent ? 'db' : $parent;

        return isset($context[$contextKey]) ? null : $map[$parent];
    }

    /** @param array<string, mixed> $definition */
    private function path(array $definition, Request $request): string
    {
        return $this->substitute((string) $definition['api'], $request);
    }

    /** @param array<string, mixed> $definition */
    private function itemPath(array $definition, Request $request, string $id): string
    {
        $path = (string) ($definition['item_api'] ?? ((string) $definition['api'].'/{id}'));

        return $this->substitute($path, $request, $id);
    }

    /**
     * Every dynamic segment is validated before being percent-encoded; CRLF,
     * spaces and injection characters never reach the Unix-socket request.
     */
    private function substitute(string $path, Request $request, ?string $id = null): string
    {
        $values = [
            '{site}' => (string) $request->query->get('site', $request->request->get('site', '')),
            '{user}' => (string) $request->query->get('user', $request->request->get('user', '')),
            '{db}' => (string) $request->query->get('db', $request->request->get('db', '')),
            '{id}' => $id ?? '',
        ];
        foreach ($values as $placeholder => $value) {
            if (!str_contains($path, $placeholder)) {
                continue;
            }
            if ('' === $value || 1 !== preg_match('/^[A-Za-z0-9_.@:~-]+$/', $value)) {
                throw new BadRequestHttpException('Некорректный параметр запроса');
            }
            $path = str_replace($placeholder, rawurlencode($value), $path);
        }
        if (!CoreApi::isSafePath($path)) {
            throw new BadRequestHttpException('Некорректный путь API');
        }

        return $path;
    }

    private function safeNumericId(string $id): int
    {
        if (!ctype_digit($id) || (int) $id < 1) {
            throw new BadRequestHttpException('Некорректный идентификатор');
        }

        return (int) $id;
    }

    /**
     * Ports that must not be given to a service: SSH, the panel's own port,
     * the remote API (when enabled) and every other service.
     *
     * @return array<int, string> port => owner
     */
    private function reservedPorts(string $excludeName = '', int $excludePort = 0): array
    {
        $reserved = [22 => 'SSH'];
        $uri = (string) (getenv('DEFAULT_URI') ?: '');
        $panelPort = (int) (parse_url($uri, PHP_URL_PORT) ?: 0);
        if ($panelPort > 0) {
            $reserved[$panelPort] = 'веб-панель';
        }
        $config = $this->safeCall('GET', '/api/v1/system/config');
        if ($config['ok'] && \is_array($config['data']) && !empty($config['data']['api_remote'])) {
            $apiPort = (int) ($config['data']['api_port'] ?? 8443);
            if ($apiPort > 0) {
                $reserved[$apiPort] = 'удалённый API';
            }
        }
        foreach ($this->listFromApi('/api/v1/services') as $service) {
            $name = (string) ($service['name'] ?? '');
            $port = (int) ($service['port'] ?? 0);
            if ($port > 0 && $name !== $excludeName && $port !== $excludePort) {
                $reserved[$port] = 'сервис '.$name;
            }
        }

        return $reserved;
    }

    /**
     * A related API list as rows. Failures degrade to an empty section rather
     * than hiding the whole site page.
     *
     * @return array<int, array<string, mixed>>
     */
    private function listFromApi(string $path): array
    {
        $result = $this->safeCall('GET', $path);
        if (!$result['ok'] || !\is_array($result['data'])) {
            return [];
        }

        return array_values(array_filter($result['data'], static fn ($row): bool => \is_array($row)));
    }

    /** @param array<string, mixed> $row */
    private function scalarRow(array $row): array
    {
        $out = [];
        foreach ($row as $key => $value) {
            if (\is_scalar($value) || null === $value) {
                $out[$key] = $value;
            } elseif (\is_array($value)) {
                $out[$key] = implode(', ', array_map(static fn ($v) => \is_scalar($v) ? (string) $v : json_encode($v), $value));
            }
        }

        return $out;
    }

    /** @param array<mixed> $data */
    private function isList(array $data): bool
    {
        return array_is_list($data);
    }

    private static function lower(string $value): string
    {
        return \function_exists('mb_strtolower') ? mb_strtolower($value) : strtolower($value);
    }

    /**
     * Filtering, sorting and paging happen in PHP (the core exposes plain
     * lists), but the browser only receives one page.
     *
     * @param array<mixed> $items
     * @return array{items: array<mixed>, total: int, q: string, sort: string, dir: string, limit: int, offset: int, query: array<string, string>}
     */
    private function paginate(array $items, Request $request): array
    {
        $q = trim((string) $request->query->get('q', ''));
        $sort = (string) $request->query->get('sort', '');
        $dir = 'desc' === strtolower((string) $request->query->get('dir', 'asc')) ? 'desc' : 'asc';
        $limit = (int) $request->query->get('limit', 50);
        if (!\in_array($limit, [25, 50, 100], true)) {
            $limit = 50;
        }
        $offset = max(0, (int) $request->query->get('offset', 0));

        if ('' !== $q) {
            $needle = self::lower($q);
            $items = array_values(array_filter($items, static function ($row) use ($needle): bool {
                if (!\is_array($row)) {
                    return str_contains(self::lower((string) $row), $needle);
                }
                foreach ($row as $value) {
                    if (\is_scalar($value) && str_contains(self::lower((string) $value), $needle)) {
                        return true;
                    }
                }

                return false;
            }));
        }
        $total = \count($items);
        if ('' !== $sort) {
            usort($items, static function ($a, $b) use ($sort, $dir): int {
                $left = \is_array($a) ? ($a[$sort] ?? null) : null;
                $right = \is_array($b) ? ($b[$sort] ?? null) : null;
                if (\is_numeric($left) && \is_numeric($right)) {
                    $result = (float) $left <=> (float) $right;
                } else {
                    $result = strcasecmp((string) $left, (string) $right);
                }

                return 'desc' === $dir ? -$result : $result;
            });
        }
        $query = [];
        foreach (['site', 'user', 'db', 'q', 'sort', 'dir', 'limit'] as $key) {
            $value = (string) $request->query->get($key, '');
            if ('' !== $value) {
                $query[$key] = $value;
            }
        }

        return [
            'items' => array_slice($items, $offset, $limit),
            'total' => $total,
            'q' => $q, 'sort' => $sort, 'dir' => $dir, 'limit' => $limit, 'offset' => $offset,
            'query' => $query,
        ];
    }

    /** @param array<string, mixed> $definition */
    private function formValues(Request $request, array $definition): array
    {
        $out = [];
        foreach ($definition['fields'] ?? [] as $field) {
            $name = (string) $field['name'];
            // An unchecked multi-choice group sends no key at all. Treat that
            // as an empty selection so edit forms can clear every checkbox.
            if ('multi' === ($field['type'] ?? 'text')) {
                $out[$name] = array_values(array_filter(array_map('intval', (array) $request->request->all($name))));
                continue;
            }
            if (!$request->request->has($name)) {
                continue;
            }
            $value = $request->request->get($name);
            // An empty optional number means "not specified" (the API applies
            // its own default), not a zero quota or zero priority.
            if ('number' === ($field['type'] ?? 'text') && '' === trim((string) $value)) {
                continue;
            }
            $out[$name] = match ($field['type'] ?? 'text') {
                'checkbox' => \in_array((string) $value, ['1', 'true', 'on'], true),
                'number', 'user', 'site' => (int) $value,
                'multi' => array_values(array_filter(array_map('intval', (array) $value))),
                'list' => array_values(array_filter(array_map('trim', explode(',', (string) $value)))),
                // Exactly one owner is allowed, but the core API takes a list.
                'owner' => array_values(array_filter([(int) $value])),
                'ids' => array_values(array_filter(array_map('intval', explode(',', (string) $value)))),
                // Select options are strings in HTML, but the core API types
                // some of them as integers (e.g. redirect code 301).
                'select' => ctype_digit((string) $value) ? (int) $value : (string) $value,
                default => (string) $value,
            };
        }

        return $out;
    }

    /** @param array<string, mixed> $created */
    private function sitePathsFlash(array $created): array
    {
        return [
            'site' => (string) ($created['root'] ?? ''),
            'public' => (string) ($created['public_root'] ?? ''),
            'user' => (string) ($created['owner_home'] ?? ''),
            'index' => (string) ($created['custom_index'] ?? 'index.php'),
        ];
    }

    /**
     * One-time connection details returned by the core in the creation
     * response only. They are placed in a short-lived cookie, never in a
     * session flash.
     *
     * @param array<string, mixed> $created
     * @return array<string, mixed>|null
     */
    private function createdSecret(string $section, array $created, Request $request): ?array
    {
        if ('sftp' === $section) {
            $account = \is_array($created['account'] ?? null) ? $created['account'] : $created;

            return [
                'title' => 'FTP-доступ создан',
                'rows' => [
                    'Логин' => (string) ($account['username'] ?? ''),
                    'Пароль (показывается один раз)' => (string) ($created['password'] ?? ''),
                    'Сервер' => $request->getHost(),
                    'Порт' => (string) (int) ($account['port'] ?? 22),
                    'Каталог при входе' => (string) ($account['home'] ?? ''),
                ],
            ];
        }
        if ('users' === $section && '' !== (string) ($created['sftp_password'] ?? '')) {
            return [
                'title' => 'Доступ по SFTP/SSH создан',
                'rows' => [
                    'Логин для SFTP/SSH' => (string) ($created['system_user'] ?? $created['username'] ?? ''),
                    'Пароль (показывается один раз)' => (string) $created['sftp_password'],
                    'Каталог при входе' => (string) ($created['system_home'] ?? ''),
                    'Сервер' => $request->getHost(),
                    'Порт' => '22',
                ],
            ];
        }
        if ('db-users' === $section && '' !== (string) ($created['password'] ?? '')) {
            return [
                'title' => 'Пользователь базы данных создан',
                'rows' => [
                    'Пользователь' => (string) ($created['username'] ?? ''),
                    'Пароль (показывается один раз)' => (string) $created['password'],
                ],
            ];
        }

        return null;
    }

    private function issueCertificate(int $siteId): void
    {
        $this->callLong('POST', '/api/v1/ssl/issue', ['site_id' => $siteId]);
        $this->addFlash('success', 0 === $siteId
            ? 'Сертификат Let’s Encrypt для домена панели выпущен'
            : 'Сертификат Let’s Encrypt выпущен, HTTPS включён');
    }

    /**
     * One-click backup from the site page. Reuses an existing policy that
     * includes the site; otherwise creates a disabled on-demand policy so the
     * archive is listed together with every other backup in the core.
     */
    private function quickBackup(int $siteId): void
    {
        $siteResult = $this->safeCall('GET', '/api/v1/sites/'.$siteId);
        $site = $siteResult['ok'] && \is_array($siteResult['data']) ? $siteResult['data'] : [];
        $domain = (string) ($site['domain'] ?? ('site '.$siteId));
        $ownerIds = $site['owner_ids'] ?? [];
        $ownerId = \is_array($ownerIds) ? (int) ($ownerIds[0] ?? 0) : (int) $ownerIds;

        $policyId = 0;
        foreach ($this->listFromApi('/api/v1/backups/policies') as $policy) {
            if (!\is_array($policy) || empty($policy['id'])) {
                continue;
            }
            $siteIds = $policy['site_ids'] ?? [];
            $siteIds = \is_array($siteIds) ? $siteIds : array_filter(array_map('trim', explode(',', (string) $siteIds)));
            if (\in_array($siteId, array_map('intval', $siteIds), true)) {
                // Reuse an on-demand policy too: running is an explicit user
                // action, and creating a new policy on every click clutters
                // the archives page.
                $policyId = (int) $policy['id'];
                break;
            }
        }

        if (0 === $policyId) {
            $bound = $this->safeCall('GET', '/api/v1/sites/'.$siteId.'/databases');
            $dbIds = $bound['ok'] && \is_array($bound['data']) ? array_map('intval', $bound['data']) : [];
            $created = $this->call('POST', '/api/v1/backups/policies', [
                'owner_id' => $ownerId,
                // Helper validates archive names with an ASCII-only pattern:
                // keep the human domain in the UI label, not in the file name.
                'name' => 'quick-'.$siteId.'-'.preg_replace('/[^a-z0-9]+/i', '-', strtolower($domain)),
                'site_ids' => [$siteId],
                'db_ids' => $dbIds,
                'schedule' => '0 4 * * *',
                'retention' => 7,
                'compression_level' => 3,
                'enabled' => false,
            ]);
            $policyId = (int) ($created['id'] ?? 0);
        }

        if (0 === $policyId) {
            throw new \RuntimeException('Не удалось создать политику бэкапа');
        }
        $this->call('POST', '/api/v1/backups/run', ['policy_id' => $policyId]);
        $this->addFlash('success', 'Резервная копия сайта поставлена в очередь — следите за ней в разделе «Бэкапы»');
    }

    /** Flips the maintenance stub from the site page; other features stay as they were. */
    private function toggleMaintenance(int $siteId): void
    {
        $current = $this->safeCall('GET', '/api/v1/sites/'.$siteId.'/features');
        $enabled = false;
        if ($current['ok'] && \is_array($current['data'])) {
            foreach ($current['data'] as $row) {
                if (!\is_array($row) || ($row['feature'] ?? '') !== 'maintenance') {
                    continue;
                }
                $enabled = !empty($row['enabled'])
                    || (($row['settings']['enabled'] ?? '') === '1');
                break;
            }
        }
        $next = !$enabled;
        $this->call('PUT', '/api/v1/sites/'.$siteId.'/features', [
            'features' => ['maintenance' => ['enabled' => $next ? '1' : '0']],
        ]);
        $this->addFlash('success', $next
            ? 'Режим обслуживания включён — сайт отвечает 503'
            : 'Режим обслуживания выключен');
    }

    private function saveFeatures(int $siteId, Request $request): void
    {
        $this->siteFeatures->save(
            $siteId,
            $this->operator()?->coreToken,
            $request->request->all('features'),
            $request->request->all('settings'),
        );
        $this->addFlash('success', 'Возможности сайта сохранены');
    }

    /** Installs or removes one CLI tool through the asynchronous job queue. */
    private function toolAction(string $key, string $action): void
    {
        if (!\in_array($action, ['install', 'remove'], true)) {
            $this->addFlash('error', 'Неизвестное действие');
            return;
        }
        $base = '/api/v1/tools/'.rawurlencode($key);
        if ('install' === $action) {
            $job = $this->call('POST', $base.'/install');
            $this->addFlash('success', \sprintf(
                'Установка %s поставлена в очередь (задание #%d).',
                $key, (int) ($job['id'] ?? 0),
            ));
            return;
        }
        $job = $this->call('DELETE', $base);
        $this->addFlash('success', \sprintf(
            'Удаление %s поставлено в очередь (задание #%d).',
            $key, (int) ($job['id'] ?? 0),
        ));
    }

    /** Service controls live on the Services page, not in Diagnostics. */
    private function serviceAction(string $name, string $action): void
    {
        $base = '/api/v1/services/'.rawurlencode($name);
        if ('install' === $action) {
            $job = $this->call('POST', $base.'/install');
            $this->addFlash('success', \sprintf(
                'Установка сервиса %s поставлена в очередь (задание #%d). Статус обновится автоматически.',
                $name, (int) ($job['id'] ?? 0),
            ));

            return;
        }
        if (!\in_array($action, ['start', 'stop', 'restart', 'reload'], true)) {
            $this->addFlash('error', 'Неизвестное действие');

            return;
        }
        $this->call('POST', $base.'/action', ['action' => $action]);
        $verbs = ['start' => 'запущен', 'stop' => 'остановлен', 'restart' => 'перезапущен', 'reload' => 'перезагружен'];
        $this->addFlash('success', \sprintf('Сервис %s: %s', $name, $verbs[$action] ?? $action));
    }

    /**
     * Newest install/remove job per service. The core runs these as jobs, so
     * the list can show the current stage instead of a frozen status badge.
     *
     * @return array<string, array<string, mixed>>
     */
    private function serviceJobs(): array
    {
        $result = $this->safeCall('GET', '/api/v1/jobs?limit=30');
        $rows = $result['ok'] && \is_array($result['data']) ? $result['data'] : [];
        $out = [];
        foreach ($rows as $job) {
            if (!\is_array($job) || !\in_array((string) ($job['type'] ?? ''), ['service.install', 'service.remove'], true)) {
                continue;
            }
            $payload = json_decode((string) ($job['payload'] ?? '{}'), true);
            $name = \is_array($payload) ? (string) ($payload['name'] ?? '') : '';
            if ('' === $name || isset($out[$name])) {
                continue; // jobs are newest first
            }
            $out[$name] = [
                'id' => (int) ($job['id'] ?? 0),
                'type' => (string) $job['type'],
                'status' => (string) ($job['status'] ?? 'queued'),
                'progress' => (string) ($job['progress'] ?? ''),
                'error' => (string) ($job['error'] ?? ''),
            ];
        }

        return $out;
    }

    /** @param array<string, array<string, mixed>> $jobs */
    private function hasActiveServiceJob(array $jobs): bool
    {
        foreach ($jobs as $job) {
            if (\in_array((string) ($job['status'] ?? ''), ['queued', 'running'], true)) {
                return true;
            }
        }

        return false;
    }

    /**
     * Newest PHP job per version (install or module change). Versions are the
     * table keys, so the list can show "устанавливается" without reading Jobs.
     *
     * @return array<string, array<string, mixed>>
     */
    private function phpJobs(): array
    {
        $result = $this->safeCall('GET', '/api/v1/jobs?limit=50');
        $rows = $result['ok'] && \is_array($result['data']) ? $result['data'] : [];
        $out = [];
        foreach ($rows as $job) {
            if (!\is_array($job) || !str_starts_with((string) ($job['type'] ?? ''), 'php.')) {
                continue;
            }
            $payload = json_decode((string) ($job['payload'] ?? '{}'), true);
            $version = \is_array($payload) ? (string) ($payload['version'] ?? '') : '';
            if ('' === $version || isset($out[$version])) {
                continue; // jobs are newest first
            }
            $out[$version] = [
                'id' => (int) ($job['id'] ?? 0),
                'type' => (string) $job['type'],
                'status' => (string) ($job['status'] ?? 'queued'),
                'progress' => (string) ($job['progress'] ?? ''),
                'error' => (string) ($job['error'] ?? ''),
            ];
        }

        return $out;
    }

    /**
     * Newest CLI tool job per tool key.
     *
     * @return array<string, array<string, mixed>>
     */
    private function toolJobs(): array
    {
        $result = $this->safeCall('GET', '/api/v1/jobs?limit=50');
        $rows = $result['ok'] && \is_array($result['data']) ? $result['data'] : [];
        $out = [];
        foreach ($rows as $job) {
            if (!\is_array($job) || !\in_array((string) ($job['type'] ?? ''), ['tool.install', 'tool.remove'], true)) {
                continue;
            }
            $payload = json_decode((string) ($job['payload'] ?? '{}'), true);
            $key = \is_array($payload) ? (string) ($payload['key'] ?? '') : '';
            if ('' === $key || isset($out[$key])) {
                continue;
            }
            $out[$key] = [
                'id' => (int) ($job['id'] ?? 0),
                'type' => (string) $job['type'],
                'status' => (string) ($job['status'] ?? 'queued'),
                'progress' => (string) ($job['progress'] ?? ''),
                'error' => (string) ($job['error'] ?? ''),
            ];
        }

        return $out;
    }

    /**
     * Reconcile database → site bindings. The core has no "databases of this
     * database" endpoint, so all sites are checked and only differing ones
     * are rewritten with PUT /sites/{id}/databases. The list holds at most one
     * site: a database belongs to exactly one site.
     *
     * @param array<int, int> $desired
     */
    private function syncDatabaseSites(int $dbId, array $desired): void
    {
        $desired = array_values(array_unique($desired));
        $result = $this->safeCall('GET', '/api/v1/sites');
        if (!$result['ok'] || !\is_array($result['data'])) {
            throw new CoreApiException('Не удалось прочитать список сайтов для привязки БД', 502, 'sites_unavailable');
        }
        foreach ($result['data'] as $site) {
            if (!\is_array($site) || !isset($site['id'])) {
                continue;
            }
            $siteId = (int) $site['id'];
            $bound = $this->safeCall('GET', '/api/v1/sites/'.$siteId.'/databases');
            $ids = $bound['ok'] && \is_array($bound['data']) ? array_map('intval', $bound['data']) : [];
            $has = \in_array($dbId, $ids, true);
            $want = \in_array($siteId, $desired, true);
            if ($has === $want) {
                continue;
            }
            $ids = $want ? [...$ids, $dbId] : array_values(array_filter($ids, static fn (int $v) => $v !== $dbId));
            $this->call('PUT', '/api/v1/sites/'.$siteId.'/databases', $ids);
        }
    }

    /** Drops fields a client must not see (e.g. choosing another owner). */
    private function visibleFields(array $definition): array
    {
        if ($this->isGranted('ROLE_ADMIN')) {
            return $definition;
        }
        $definition['fields'] = \array_values(\array_filter(
            $definition['fields'] ?? [],
            static fn (array $field): bool => !($field['admin_only'] ?? false),
        ));

        return $definition;
    }

    /** Fills derived fields that the operator should not type by hand. */
    private function postProcess(string $section, array $values): array
    {
        if ('sites' === $section && !empty($values['domain'])) {
            // The directory name is always derived from the domain; never trust
            // a stale value left in the hidden field by an earlier attempt.
            $values['name'] = $this->slug(DomainName::toAscii((string) $values['domain']));
        }
        if ('policies' === $section && !$this->isGranted('ROLE_ADMIN')) {
            // Clients always own their backup policies; the owner field is
            // hidden from them and must never come from the POST body.
            $values['owner_id'] = $this->operator()?->coreId ?? 0;
        }

        return $values;
    }

    /**
     * Ownership metadata for the backup policy form: sites and databases are
     * listed for everyone for admins, and the browser disables entries that
     * do not belong to the selected owner. Admin-owned policies may target
     * data of any user, so administrator ids are passed separately.
     *
     * @return array{site_owners: array<string, string>, db_owners: array<string, string>, admin_ids: list<string>}
     */
    private function policyFormMeta(): array
    {
        $meta = ['site_owners' => [], 'db_owners' => [], 'admin_ids' => []];
        if (!$this->isGranted('ROLE_ADMIN')) {
            return $meta;
        }
        $sites = $this->safeCall('GET', '/api/v1/sites');
        foreach ($sites['ok'] && \is_array($sites['data']) ? $sites['data'] : [] as $site) {
            if (!\is_array($site) || !isset($site['id'])) {
                continue;
            }
            $owners = $site['owner_ids'] ?? [];
            $owners = \is_array($owners) ? $owners : [$owners];
            $meta['site_owners'][(string) $site['id']] = (string) ((int) ($owners[0] ?? 0));
        }
        $databases = $this->safeCall('GET', '/api/v1/databases');
        foreach ($databases['ok'] && \is_array($databases['data']) ? $databases['data'] : [] as $db) {
            if (!\is_array($db) || !isset($db['id'])) {
                continue;
            }
            $meta['db_owners'][(string) $db['id']] = (string) ((int) ($db['owner_id'] ?? 0));
        }
        $users = $this->safeCall('GET', '/api/v1/users');
        foreach ($users['ok'] && \is_array($users['data']) ? $users['data'] : [] as $user) {
            if (\is_array($user) && 'admin' === ($user['role'] ?? '') && isset($user['id'])) {
                $meta['admin_ids'][] = (string) $user['id'];
            }
        }

        return $meta;
    }

    /** Converts stored comma strings back into arrays for multi selects. */
    private function normalizeValues(array $definition, array $values): array
    {
        foreach ($definition['fields'] ?? [] as $field) {
            $name = (string) $field['name'];
            if (!isset($values[$name])) {
                continue;
            }
            if ('owner' === ($field['type'] ?? '')) {
                $ids = array_filter(array_map('trim', explode(',', (string) $values[$name])));
                $values[$name] = [(int) array_shift($ids)];
            } elseif ('multi' === ($field['type'] ?? '')) {
                $values[$name] = array_values(array_filter(array_map('intval', explode(',', (string) $values[$name]))));
            }
        }

        return $values;
    }

    /** Domain -> safe site directory name (2..32 chars, no double hyphens). */
    private function slug(string $domain): string
    {
        $slug = strtolower((string) preg_replace('/[^a-z0-9]+/', '-', strtolower($domain)));
        while (str_contains($slug, '--')) {
            $slug = str_replace('--', '-', $slug);
        }
        $slug = rtrim(substr(trim($slug, '-'), 0, 32), '-');
        if (\strlen($slug) < 2) {
            $slug = '' === $slug ? 'site' : 'site-'.$slug;
        }

        return rtrim($slug, '-');
    }
}
