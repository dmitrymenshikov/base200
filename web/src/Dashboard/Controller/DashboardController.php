<?php

declare(strict_types=1);

namespace App\Dashboard\Controller;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;
use App\Dashboard\Service\MetricsSnapshot;
use App\Resource\AbstractPanelController;
use App\Security\Model\Entity\PanelUserSettings;
use Doctrine\ORM\EntityManagerInterface;
use Symfony\Component\HttpFoundation\JsonResponse;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;

final class DashboardController extends AbstractPanelController
{
    public function __construct(
        CoreApi $core,
        private readonly MetricsSnapshot $metrics,
        private readonly EntityManagerInterface $em,
    ) {
        parent::__construct($core);
    }

    /** @var array<int, string> */
    private const PERIODS = [10 => '10 мин', 60 => '1 час', 1440 => '24 часа'];

    #[Route('/', name: 'panel_home', methods: ['GET'])]
    public function index(Request $request): Response
    {
        $period = (int) $request->query->get('period', 10);
        if (!isset(self::PERIODS[$period])) {
            $period = 10;
        }
        $endpoints = [
            'status' => '/api/v1/system/status',
            'metrics' => '/api/v1/metrics?minutes='.$period,
            'sites' => '/api/v1/sites',
            'databases' => '/api/v1/databases',
            'certificates' => '/api/v1/ssl/certificates',
            'backups' => '/api/v1/backups',
            'jobs' => '/api/v1/jobs',
            'audit' => '/api/v1/audit',
            'services' => '/api/v1/services',
            'events' => '/api/v1/events',
            'php' => '/api/v1/php/versions',
            'mail' => '/api/v1/mail/activity',
        ];
        if (!$this->isGranted('ROLE_ADMIN')) {
            // Admin-only sections are not requested at all: their 403s would
            // only turn into "данные недоступны" noise on every client page.
            unset($endpoints['jobs'], $endpoints['audit'], $endpoints['services'], $endpoints['php'], $endpoints['events'], $endpoints['mail']);
        }
        $data = [];
        $errors = [];
        foreach ($endpoints as $key => $path) {
            $result = $this->safeCall('GET', $path);
            $data[$key] = $result['data'];
            if (!$result['ok']) {
                $errors[$key] = $result['error'];
            }
        }
        // Keys skipped for clients still exist, so the template and attention
        // logic never touch an undefined index.
        $data += ['jobs' => [], 'audit' => [], 'services' => [], 'php' => [], 'events' => [], 'mail' => []];

        $latest = $data['metrics']['latest'] ?? null;
        $history = $data['metrics']['history'] ?? [];
        $chart = $this->metrics->chart(\is_array($history) ? $history : [], 600, 150);

        $services = \is_array($data['services']) ? $data['services'] : [];
        // Optional services are all present in the API (so the operator can
        // install them), but the dashboard health count must include only
        // those actually installed.
        $installedServices = array_values(array_filter($services, static fn ($service): bool => \is_array($service) && !empty($service['installed'])));

        $attention = $this->attention(
            \is_array($data['jobs']) ? $data['jobs'] : [],
            \is_array($data['certificates']) ? $data['certificates'] : [],
            \is_array($data['sites']) ? $data['sites'] : [],
            \is_array($data['php']) ? $data['php'] : [],
            $installedServices,
            \is_array($latest) ? $latest : [],
            $this->alertThresholds(),
            $this->isGranted('ROLE_ADMIN'),
            \is_array($data['mail'] ?? null) ? $data['mail'] : [],
        );
        // Items acknowledged earlier by this operator keep a compact row;
        // only genuinely new ones get the full banner again.
        $seenIds = $this->settings()?->getDashboardAttentionSeen() ?? [];
        $attentionNew = [];
        $attentionSeen = [];
        foreach ($attention as $item) {
            if (\in_array($item['id'], $seenIds, true)) {
                $attentionSeen[] = $item;
            } else {
                $attentionNew[] = $item;
            }
        }

        $rootDisk = [];
        foreach (\is_array($latest['disks'] ?? null) ? $latest['disks'] : [] as $disk) {
            if (\is_array($disk) && (($disk['mount'] ?? '') === '/' || [] === $rootDisk)) {
                $rootDisk = $disk;
                if (($disk['mount'] ?? '') === '/') {
                    break;
                }
            }
        }
        $activeServices = 0;
        foreach ($installedServices as $service) {
            if ('active' === ($service['status'] ?? '') || !empty($service['active'])) {
                ++$activeServices;
            }
        }
        $uptime = $this->uptime(\is_array($latest) ? ($latest['uptime_seconds'] ?? null) : null);

        $range = static function (array $values): string {
            if ([] === $values) {
                return '—';
            }
            $nice = static fn (float $v): string => number_format($v, 0, ',', '').'';

            return $nice(min($values)).'–'.$nice(max($values)).'%';
        };
        $chart['range_cpu'] = $range(\is_array($chart['cpu_values'] ?? null) ? $chart['cpu_values'] : []);
        $chart['range_memory'] = $range(\is_array($chart['memory_values'] ?? null) ? $chart['memory_values'] : []);
        $chart['range_disk'] = $range(\is_array($chart['disk_values'] ?? null) ? $chart['disk_values'] : []);

        return $this->render('admin/dashboard.html.twig', [
            'active' => 'home',
            'status' => $data['status'],
            'latest' => \is_array($latest) ? $latest : [],
            'history' => \is_array($history) ? $history : [],
            'period' => $period,
            'periods' => self::PERIODS,
            'chart' => $chart,
            'sites' => \is_array($data['sites']) ? $data['sites'] : [],
            'databases' => \is_array($data['databases']) ? $data['databases'] : [],
            'certificates' => \is_array($data['certificates']) ? $data['certificates'] : [],
            'backups' => \is_array($data['backups']) ? $data['backups'] : [],
            'jobs' => \is_array($data['jobs']) ? $data['jobs'] : [],
            'audit' => \is_array($data['audit']) ? $data['audit'] : [],
            'services' => $installedServices,
            'events' => \is_array($data['events']) ? $data['events'] : [],
            'errors' => $errors,
            'attention' => $attentionNew,
            'attentionSeen' => $attentionSeen,
            'rootDisk' => $rootDisk,
            'activeServices' => $activeServices,
            'uptime' => $uptime,
            'sslSiteIds' => array_fill_keys(array_map('intval', array_filter(array_map(static fn ($c): mixed => \is_array($c) ? ($c['site_id'] ?? null) : null, \is_array($data['certificates']) ? $data['certificates'] : []))), true),

            'now' => new \DateTimeImmutable(),
        ]);
    }

    /** Server uptime from /proc/uptime, formatted for the dashboard metric. */
    private function uptime(mixed $seconds): array
    {
        if (!is_numeric($seconds) || (float) $seconds <= 0) {
            return ['value' => '—', 'since' => null];
        }
        $seconds = (int) $seconds;
        $days = intdiv($seconds, 86400);
        $hours = intdiv($seconds % 86400, 3600);
        $minutes = intdiv($seconds % 3600, 60);
        if ($days > 0) {
            $value = \sprintf('%d дн %d ч', $days, $hours);
        } elseif ($hours > 0) {
            $value = \sprintf('%d ч %d мин', $hours, $minutes);
        } else {
            $value = \sprintf('%d мин', $minutes);
        }

        return [
            'value' => $value,
            'since' => (new \DateTimeImmutable())->modify('-'.$seconds.' seconds'),
        ];
    }

    /**
     * Graceful system reboot. The core enables every required module at boot
     * before scheduling `systemctl reboot`, so the panel comes back by itself.
     * We render a waiting page instead of redirecting: by the time the browser
     * would follow the redirect, nginx/php-fpm may already be stopping.
     */
    #[Route('/dashboard/reboot', name: 'panel_system_reboot', methods: ['POST'])]
    public function reboot(Request $request): Response
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        if (!$this->isCsrfTokenValid('system-reboot', (string) $request->request->get('_token'))) {
            throw $this->createAccessDeniedException('Invalid reboot confirmation token');
        }

        try {
            $result = $this->call('POST', '/api/v1/system/reboot');
        } catch (CoreApiException $e) {
            $this->addFlash('error', 'Не удалось перезагрузить сервер: '.$e->getMessage());

            return $this->redirectToRoute('panel_home');
        }

        return $this->render('admin/rebooting.html.twig', [
            'active' => 'home',
            'status' => (string) ($result['status'] ?? 'rebooting'),
            'enabled' => \is_array($result['enabled'] ?? null) ? $result['enabled'] : [],
            'warnings' => \is_array($result['warnings'] ?? null) ? $result['warnings'] : [],
        ]);
    }

    /** Polled by the waiting page: core reports enabled/active state per unit. */
    #[Route('/dashboard/reboot/check', name: 'panel_system_reboot_check', methods: ['GET'])]
    public function rebootCheck(): JsonResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        try {
            $result = $this->call('GET', '/api/v1/system/boot-check');
        } catch (CoreApiException $e) {
            return new JsonResponse(['ok' => false, 'error' => $e->getMessage()], 503);
        }

        return new JsonResponse($result);
    }

    /** Remember the current items for this operator; new ones will use the big banner again. */
    #[Route('/dashboard/attention/dismiss', name: 'panel_attention_dismiss', methods: ['POST'])]
    public function dismissAttention(Request $request): JsonResponse
    {
        if (!$this->isCsrfTokenValid('attention-dismiss', (string) $request->request->get('_token'))) {
            return new JsonResponse(['ok' => false, 'error' => 'invalid token'], 403);
        }
        $operator = $this->operator();
        if (null === $operator) {
            return new JsonResponse(['ok' => false, 'error' => 'not authenticated'], 401);
        }

        // PdoSessionHandler holds a SQLite write transaction for the whole
        // session. Close it explicitly before touching panel.db.
        if (\PHP_SESSION_ACTIVE === session_status()) {
            session_write_close();
        }

        $current = $this->currentAttention();
        $settings = $this->settings();
        if (null === $settings) {
            $settings = new PanelUserSettings($operator->username);
            $this->em->persist($settings);
        }
        $seen = $settings->getDashboardAttentionSeen();
        foreach ($current as $item) {
            $seen[] = $item['id'];
        }
        $settings->setDashboardAttentionSeen($seen);
        $settings->setDashboardAttentionDismissedAt(new \DateTimeImmutable());
        $this->em->persist($settings);
        $this->em->flush();

        return new JsonResponse(['ok' => true]);
    }

    private function settings(): ?PanelUserSettings
    {
        $username = $this->operator()?->username;
        if (null === $username) {
            return null;
        }

        return $this->em->getRepository(PanelUserSettings::class)->find($username);
    }

    /** @return array<int, array<string, string>> */
    private function currentAttention(): array
    {
        $data = [];
        foreach ([
            'jobs' => '/api/v1/jobs',
            'certificates' => '/api/v1/ssl/certificates',
            'sites' => '/api/v1/sites',
            'php' => '/api/v1/php/versions',
            'services' => '/api/v1/services',
            'mail' => '/api/v1/mail/activity',
        ] as $key => $path) {
            $result = $this->safeCall('GET', $path);
            $data[$key] = $result['ok'] ? $result['data'] : [];
        }
        $services = \is_array($data['services']) ? $data['services'] : [];
        $installed = array_values(array_filter($services, static fn ($service): bool => \is_array($service) && !empty($service['installed'])));

        return $this->attention(
            \is_array($data['jobs']) ? $data['jobs'] : [],
            \is_array($data['certificates']) ? $data['certificates'] : [],
            \is_array($data['sites']) ? $data['sites'] : [],
            \is_array($data['php']) ? $data['php'] : [],
            $installed,
            [],
            $this->alertThresholds(),
            $this->isGranted('ROLE_ADMIN'),
            \is_array($data['mail'] ?? null) ? $data['mail'] : [],
        );
    }

    /**
     * Admin-configured CPU/memory alert thresholds (metrics.alert_cpu /
     * metrics.alert_memory). Clients cannot read the system config, so they
     * never get threshold alerts; the defaults match the core's.
     *
     * @return array{cpu: float, memory: float}
     */
    private function alertThresholds(): array
    {
        $thresholds = ['cpu' => 90.0, 'memory' => 90.0];
        if (!$this->isGranted('ROLE_ADMIN')) {
            return $thresholds;
        }
        $result = $this->safeCall('GET', '/api/v1/system/config');
        $config = $result['ok'] && \is_array($result['data']) ? $result['data'] : [];
        foreach (['cpu' => 'metrics_alert_cpu', 'memory' => 'metrics_alert_memory'] as $key => $field) {
            $value = $config[$field] ?? null;
            if (is_numeric($value)) {
                $thresholds[$key] = (float) $value;
            }
        }

        return $thresholds;
    }

    /**
     * Real "needs attention" items, ordered by urgency. Every item carries a
     * direct link to the screen where it can be resolved.
     *
     * @param array<mixed> $jobs
     * @param array<mixed> $certificates
     * @param array<mixed> $sites
     * @param array<mixed> $phpVersions
     * @param array<mixed> $services
     * @param array<string, mixed> $latest
     * @param array{cpu: float, memory: float} $thresholds
     * @param array<string, mixed> $mailActivity
     * @return array<int, array<string, string>>
     */
    private function attention(array $jobs, array $certificates, array $sites, array $phpVersions, array $services, array $latest = [], array $thresholds = ['cpu' => 90.0, 'memory' => 90.0], bool $isAdmin = true, array $mailActivity = []): array
    {
        $items = [];
        $now = time();

        if ($isAdmin) {
            $addedOld = 0;
            foreach (\is_array($mailActivity['alerts'] ?? null) ? $mailActivity['alerts'] : [] as $alert) {
                if ($addedOld >= 2 || !\is_array($alert)) {
                    break;
                }
                $items[] = [
                    'id' => (string) ($alert['id'] ?? 'mail:alert'),
                    'tone' => 'danger',
                    'title' => (string) ($alert['title'] ?? 'Подозрительная почтовая активность'),
                    'meta' => (string) ($alert['meta'] ?? '') . ' · проверьте раздел «Почта»',
                    'link' => $this->generateUrl('panel_mail'),
                    'label' => 'Почта',
                ];
                ++$addedOld;
            }
        }

        // Load alerts come from the admin-configured thresholds; they are a
        // signal only — nothing is throttled or stopped automatically.
        $cpu = (float) ($latest['cpu']['used_percent'] ?? 0);
        if ($isAdmin && $cpu >= $thresholds['cpu']) {
            $items[] = [
                'id' => 'load:cpu',
                'tone' => 'warn',
                'title' => 'Нагрузка CPU выше порога',
                'meta' => \sprintf('сейчас %.0f%% при пороге %.0f%% · смотрите диагностику: кто нагружает сервер', $cpu, $thresholds['cpu']),
                'link' => $this->generateUrl('panel_diagnostics'),
                'label' => 'Диагностика',
            ];
        }
        $memory = (float) ($latest['memory']['used_percent'] ?? 0);
        if ($isAdmin && $memory >= $thresholds['memory']) {
            $items[] = [
                'id' => 'load:memory',
                'tone' => 'warn',
                'title' => 'Память выше порога',
                'meta' => \sprintf('сейчас %.0f%% при пороге %.0f%% · проверьте тяжёлые процессы и сайты', $memory, $thresholds['memory']),
                'link' => $this->generateUrl('panel_diagnostics'),
                'label' => 'Диагностика',
            ];
        }

        // Job, PHP-version and service screens are admin-only: a client must
        // never receive a notification that opens an admin section (and fails).
        foreach ($jobs as $job) {
            if (!$isAdmin || !\is_array($job) || 'failed' !== ($job['status'] ?? '')) {
                continue;
            }
            $items[] = [
                'id' => 'job:'.($job['id'] ?? ''),
                'tone' => 'danger',
                'title' => 'Задание завершилось ошибкой',
                'meta' => trim((string) ($job['type'] ?? 'job').' #'.($job['id'] ?? '').' · '.($job['error'] ?? 'без деталей')),
                'link' => $this->generateUrl('panel_resource_list', ['section' => 'jobs']),
                'label' => 'Задания',
            ];
            break;
        }

        $expiring = [];
        foreach ($certificates as $cert) {
            if (!\is_array($cert) || '' === (string) ($cert['expires_at'] ?? '')) {
                continue;
            }
            $expires = strtotime((string) $cert['expires_at']);
            if (false === $expires) {
                continue;
            }
            $days = (int) floor(($expires - $now) / 86400);
            if ($days >= 0 && $days <= 30) {
                $expiring[] = ['days' => $days, 'id' => (string) ($cert['id'] ?? '')];
            }
        }
        if ([] !== $expiring) {
            usort($expiring, static fn (array $a, array $b): int => $a['days'] <=> $b['days']);
            $days = $expiring[0]['days'];
            $items[] = [
                'id' => 'cert:'.$expiring[0]['id'],
                'tone' => 'warn',
                'title' => 0 === $days ? 'Сертификат истекает сегодня' : 'Сертификат истекает через '.$days.' дн.',
                'meta' => 'certbot продлевает автоматически; проверьте, если срок не обновился',
                'link' => $this->generateUrl('panel_resource_list', ['section' => 'ssl']),
                'label' => 'Сертификаты',
            ];
        }

        $eol = [];
        foreach ($isAdmin ? $phpVersions : [] as $row) {
            if (\is_array($row) && 'eol' === ($row['status'] ?? '')) {
                $eol[] = (string) ($row['version'] ?? '');
            }
        }
        foreach ($sites as $site) {
            if (!\is_array($site) || !\in_array((string) ($site['php_version'] ?? ''), $eol, true)) {
                continue;
            }
            $items[] = [
                'id' => 'php:'.($site['id'] ?? ''),
                'tone' => 'warn',
                'title' => 'Сайт на EOL-версии PHP',
                'meta' => trim((string) ($site['domain'] ?? 'site').' · PHP '.($site['php_version'] ?? '').' больше не получает обновлений безопасности'),
                'link' => $this->generateUrl('panel_resource_list', ['section' => 'php']),
                'label' => 'Версии PHP',
            ];
            break;
        }

        $down = [];
        foreach ($isAdmin ? $services : [] as $service) {
            if (\is_array($service) && \in_array((string) ($service['name'] ?? ''), ['nginx', 'php8.4-fpm', 'base200d'], true)
                && 'active' !== ($service['status'] ?? '') && !($service['active'] ?? false)) {
                $down[] = (string) $service['name'];
            }
        }
        if ([] !== $down) {
            sort($down);
            $items[] = [
                'id' => 'service:'.implode(',', $down),
                'tone' => 'danger',
                'title' => 'Сервис не активен',
                'meta' => implode(', ', $down).' — сайты могут быть недоступны',
                'link' => $this->generateUrl('panel_diagnostics'),
                'label' => 'Диагностика',
            ];
        }

        return array_slice($items, 0, 4);
    }

    /**
     * Lightweight JSON feed for the header load indicators. Reads the shared
     * snapshot, so polling never adds a synchronous call to the Go daemon
     * more than once per snapshot TTL. The chart is reduced server-side
     * exactly like the dashboard chart; no JavaScript chart library is needed.
     */
    #[Route('/metrics/live', name: 'panel_metrics_live', methods: ['GET'])]
    public function live(): JsonResponse
    {
        $snapshot = $this->metrics->get();
        if (true !== ($snapshot['ok'] ?? false)) {
            return new JsonResponse(['ok' => false, 'error' => 'metrics unavailable'], 502);
        }

        return new JsonResponse($snapshot);
    }
}
