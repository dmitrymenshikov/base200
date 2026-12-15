<?php

declare(strict_types=1);

namespace App\Mail\Controller;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;
use App\Resource\AbstractPanelController;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;

/** Outgoing mail relay: send-only Postfix, smarthost settings, monitoring, DNS. */
final class MailController extends AbstractPanelController
{
    public function __construct(CoreApi $core)
    {
        parent::__construct($core);
    }

    #[Route('/mail', name: 'panel_mail', methods: ['GET', 'POST'])]
    public function index(Request $request): Response
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');

        if ($request->isMethod('POST')) {
            if (!$this->isCsrfTokenValid('mail', (string) $request->request->get('_token'))) {
                throw $this->createAccessDeniedException('Invalid mail CSRF token');
            }
            $action = (string) $request->request->get('action', '');
            try {
                if ('install' === $action) {
                    $job = $this->call('POST', '/api/v1/mail/install');
                    $this->addFlash('success', \sprintf('Установка Postfix поставлена в очередь (задание #%d).', (int) ($job['id'] ?? 0)));
                } elseif ('config' === $action) {
                    $this->call('PATCH', '/api/v1/mail/config', [
                        'mode' => (string) $request->request->get('mode', 'direct'),
                        'host' => trim((string) $request->request->get('host', '')),
                        'port' => (int) $request->request->get('port', 587),
                        'username' => trim((string) $request->request->get('username', '')),
                        'password' => (string) $request->request->get('password', ''),
                        'tls' => (string) $request->request->get('tls', 'starttls'),
                    ]);
                    $this->addFlash('success', 'Настройки почты применены');
                } else {
                    $this->addFlash('error', 'Неизвестное действие');
                }
            } catch (CoreApiException $e) {
                $this->addFlash('error', 'Не удалось применить настройки почты: '.$e->getMessage());
            }

            return $this->redirectToRoute('panel_mail');
        }

        $overview = $this->safeCall('GET', '/api/v1/mail');
        $activity = $this->safeCall('GET', '/api/v1/mail/activity');
        $logs = $this->safeCall('GET', '/api/v1/mail/logs?lines=200');
        $sitesResult = $this->safeCall('GET', '/api/v1/sites');
        $jobsResult = $this->safeCall('GET', '/api/v1/jobs?limit=30');

        $sites = $sitesResult['ok'] && \is_array($sitesResult['data']) ? $sitesResult['data'] : [];
        $siteOptions = [];
        foreach ($sites as $site) {
            if (\is_array($site) && isset($site['id'], $site['domain'])) {
                $siteOptions[(int) $site['id']] = (string) $site['domain'];
            }
        }
        $selectedSite = (int) $request->query->get('site', 0);
        if (!isset($siteOptions[$selectedSite]) && [] !== $siteOptions) {
            $selectedSite = (int) array_key_first($siteOptions);
        }
        $selector = trim((string) $request->query->get('selector', ''));
        $dnsReport = null;
        $dnsError = null;
        if ($selectedSite > 0 && isset($siteOptions[$selectedSite])) {
            $params = ['domain' => $siteOptions[$selectedSite]];
            if ('' !== $selector) {
                $params['selector'] = $selector;
            }
            $dns = $this->safeCall('GET', '/api/v1/mail/dns?'.http_build_query($params));
            if ($dns['ok'] && \is_array($dns['data'])) {
                $dnsReport = $dns['data'];
            } else {
                $dnsError = (string) ($dns['error'] ?? 'DNS-проверка недоступна');
            }
        }

        $mailJob = null;
        foreach ($jobsResult['ok'] && \is_array($jobsResult['data']) ? $jobsResult['data'] : [] as $job) {
            if (\is_array($job) && 'mail.install' === ($job['type'] ?? '')) {
                $mailJob = $job;
                break;
            }
        }

        return $this->render('admin/mail.html.twig', [
            'active' => 'mail',
            'overview' => $overview['ok'] && \is_array($overview['data']) ? $overview['data'] : [],
            'error' => $overview['ok'] ? null : ($overview['error'] ?? 'API недоступен'),
            'activity' => $activity['ok'] && \is_array($activity['data']) ? $activity['data'] : [],
            'activityError' => $activity['ok'] ? null : ($activity['error'] ?? null),
            'logs' => $logs['ok'] && \is_array($logs['data']) ? $logs['data'] : [],
            'mailJob' => $mailJob,
            'mailJobActive' => $mailJob && \in_array($mailJob['status'] ?? '', ['queued', 'running'], true),
            'siteOptions' => $siteOptions,
            'selectedSite' => $selectedSite,
            'selector' => $selector,
            'dnsReport' => $dnsReport,
            'dnsError' => $dnsError,
        ]);
    }
}
