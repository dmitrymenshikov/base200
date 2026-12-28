<?php

declare(strict_types=1);

namespace App\Resource\Controller;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;
use App\Resource\AbstractPanelController;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;

/** Site worker daemons: create/start/stop/delete through the core API. */
final class WorkerController extends AbstractPanelController
{
    public function __construct(CoreApi $core)
    {
        parent::__construct($core);
    }

    #[Route('/r/sites/{id}/workers', name: 'panel_site_worker_create', methods: ['POST'], requirements: ['id' => '\d+'])]
    public function create(Request $request, string $id): Response
    {
        $this->requireCsrfToken($request);
        $siteId = (int) $id;
        try {
            $this->call('POST', '/api/v1/sites/'.$siteId.'/workers', [
                'name' => trim((string) $request->request->get('name', '')),
                'command' => trim((string) $request->request->get('command', '')),
            ]);
            $this->addFlash('success', 'Воркер создан и запущен');
        } catch (CoreApiException $e) {
            $this->addFlash('error', 'Не удалось создать воркер: '.$e->getMessage());
        }

        return $this->redirectToRoute('panel_site_settings', ['id' => $siteId, 'tab' => 'workers']);
    }

    #[Route('/r/sites/{id}/workers/{worker}/{action}', name: 'panel_site_worker_action', methods: ['POST'], requirements: ['id' => '\d+', 'worker' => '\d+', 'action' => 'start|stop|restart'])]
    public function action(Request $request, string $id, string $worker, string $action): Response
    {
        $this->requireCsrfToken($request);
        $siteId = (int) $id;
        try {
            $this->call('POST', '/api/v1/sites/'.$siteId.'/workers/'.(int) $worker.'/action', ['action' => $action]);
            $verbs = ['start' => 'запущен', 'stop' => 'остановлен', 'restart' => 'перезапущен'];
            $this->addFlash('success', 'Воркер '.($verbs[$action] ?? $action));
        } catch (CoreApiException $e) {
            $this->addFlash('error', 'Не удалось управлять воркером: '.$e->getMessage());
        }

        return $this->redirectToRoute('panel_site_settings', ['id' => $siteId, 'tab' => 'workers']);
    }

    #[Route('/r/sites/{id}/workers/{worker}/delete', name: 'panel_site_worker_delete', methods: ['POST'], requirements: ['id' => '\d+', 'worker' => '\d+'])]
    public function delete(Request $request, string $id, string $worker): Response
    {
        $this->requireCsrfToken($request);
        $siteId = (int) $id;
        try {
            $this->call('DELETE', '/api/v1/sites/'.$siteId.'/workers/'.(int) $worker);
            $this->addFlash('success', 'Воркер удалён');
        } catch (CoreApiException $e) {
            $this->addFlash('error', 'Не удалось удалить воркер: '.$e->getMessage());
        }

        return $this->redirectToRoute('panel_site_settings', ['id' => $siteId, 'tab' => 'workers']);
    }

    private function requireCsrfToken(Request $request): void
    {
        if (!$this->isCsrfTokenValid('action', (string) $request->request->get('_token'))) {
            throw $this->createAccessDeniedException('Invalid CSRF token');
        }
    }
}
