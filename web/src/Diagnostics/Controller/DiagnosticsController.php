<?php

declare(strict_types=1);

namespace App\Diagnostics\Controller;

use App\Dashboard\Service\MetricsSnapshot;
use App\Resource\AbstractPanelController;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;

/** Read-only recovery console: stays usable while site DBMS services are down. */
final class DiagnosticsController extends AbstractPanelController
{
    public function __construct(
        \App\Core\CoreApi $core,
        private readonly MetricsSnapshot $metrics,
    ) {
        parent::__construct($core);
    }

    #[Route('/diagnostics', name: 'panel_diagnostics', methods: ['GET'])]
    public function index(Request $request): Response
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $result = $this->safeCall('GET', '/api/v1/system/status');
        $services = $this->safeCall('GET', '/api/v1/services');
        $events = $this->safeCall('GET', '/api/v1/events?limit=50');
        $jobs = $this->safeCall('GET', '/api/v1/jobs');
        $snapshot = $this->metrics->get();

        // Per-site load: requests, 5xx, CPU/RSS and disk for one window.
        $windows = ['1h' => '1 час', '24h' => '24 часа', '7d' => '7 дней'];
        $window = (string) $request->query->get('window', '1h');
        if (!isset($windows[$window])) {
            $window = '1h';
        }
        $siteUsage = $this->safeCall('GET', '/api/v1/sites/usage?window='.$window);
        $usageRows = \is_array($siteUsage['data']['sites'] ?? null) ? $siteUsage['data']['sites'] : [];

        $status = \is_array($result['data']) ? $result['data'] : [];
        $serviceRows = \is_array($services['data']) ? $services['data'] : [];
        $eventRows = \is_array($events['data']) ? $events['data'] : [];
        $jobRows = \is_array($jobs['data']) ? $jobs['data'] : [];

        $checks = [];
        $checks[] = [
            'title' => 'Ядро и API',
            'state' => $result['ok'] ? 'ok' : 'bad',
            'detail' => $result['ok'] ? 'Локальный API отвечает' : ($result['error'] ?? 'API недоступен'),
            'link' => null, 'link_label' => '',
        ];
        $helperOk = !empty($status['helper']['reachable']);
        $checks[] = [
            'title' => 'Помощник',
            'state' => $helperOk ? 'ok' : 'bad',
            'detail' => $helperOk ? 'RPC помощника доступен' : 'Привилегированные операции будут недоступны',
            'link' => null, 'link_label' => '',
        ];
        $storageOk = !empty($status['database']['ok']);
        $checks[] = [
            'title' => 'Хранилище ядра',
            'state' => $storageOk ? 'ok' : 'bad',
            'detail' => $storageOk ? 'SQLite доступна' : 'Проверьте /var/lib/base200/base200.db',
            'link' => null, 'link_label' => '',
        ];

        $coreUnits = ['nginx', 'php8.4-fpm'];
        $down = [];
        foreach ($serviceRows as $row) {
            if (!\is_array($row)) {
                continue;
            }
            $name = (string) ($row['name'] ?? '');
            if (\in_array($name, $coreUnits, true) && ($row['status'] ?? '') !== 'active') {
                $down[] = $name;
            }
        }
        $checks[] = [
            'title' => 'Web-сервер и PHP',
            'state' => [] === $down ? 'ok' : 'bad',
            'detail' => [] === $down ? 'nginx и PHP-FPM активны' : 'Не активны: '.implode(', ', $down),
            'link' => $this->generateUrl('panel_resource_list', ['section' => 'services']),
            'link_label' => 'Сервисы →',
        ];

        $failed = 0;
        $active = 0;
        foreach ($jobRows as $row) {
            if (!\is_array($row)) {
                continue;
            }
            $state = (string) ($row['status'] ?? '');
            if ('failed' === $state) {
                ++$failed;
            } elseif (\in_array($state, ['queued', 'running'], true)) {
                ++$active;
            }
        }
        $checks[] = [
            'title' => 'Фоновые задания',
            'state' => $failed > 0 ? 'bad' : ($active > 0 ? 'warn' : 'ok'),
            'detail' => $failed > 0 ? $failed.' заданий завершилось ошибкой' : ($active > 0 ? $active.' заданий в работе' : 'Ошибок нет'),
            'link' => $this->generateUrl('panel_resource_list', ['section' => 'jobs']),
            'link_label' => 'Задания →',
        ];

        $diskPercent = (float) ($snapshot['disk_used_percent'] ?? 0);
        $checks[] = [
            'title' => 'Диск',
            'state' => $diskPercent >= 90 ? 'bad' : ($diskPercent >= 75 ? 'warn' : 'ok'),
            'detail' => $diskPercent > 0 ? number_format($diskPercent, 0).'% занято на '.(string) ($snapshot['disk_mount'] ?? '/') : 'Нет данных метрик',
            'link' => $this->generateUrl('panel_home'),
            'link_label' => 'Метрики →',
        ];

        $recentErrors = 0;
        foreach ($eventRows as $row) {
            if (\is_array($row) && \in_array((string) ($row['level'] ?? ''), ['error', 'warning', 'warn'], true)) {
                ++$recentErrors;
            }
        }
        $checks[] = [
            'title' => 'События',
            'state' => $recentErrors > 0 ? 'warn' : 'ok',
            'detail' => $recentErrors > 0 ? $recentErrors.' тревожных событий за последние 50' : 'Тревожных событий нет',
            'link' => null, 'link_label' => '',
        ];

        $problems = array_values(array_filter($checks, static fn (array $c): bool => 'ok' !== $c['state']));

        return $this->render('admin/diagnostics.html.twig', [
            'active' => 'diagnostics',
            'status' => $status,
            'services' => $serviceRows,
            'events' => $eventRows,
            'jobs' => $jobRows,
            'checks' => $checks,
            'problems' => $problems,
            'usage' => $usageRows,
            'usageWindow' => $window,
            'usageWindows' => $windows,
            'usageCollector' => (bool) ($siteUsage['data']['collector'] ?? false),
            'usageError' => $siteUsage['ok'] ? null : $siteUsage['error'],
            'error' => $result['ok'] ? null : $result['error'],
        ]);
    }
}
