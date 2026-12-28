<?php

declare(strict_types=1);

namespace App\Diagnostics\Controller;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;
use App\Resource\AbstractPanelController;
use Symfony\Component\HttpFoundation\JsonResponse;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;

/** Panel update page: current version, daily check results, notes and one-click update. */
final class UpdatesController extends AbstractPanelController
{
    public function __construct(CoreApi $core)
    {
        parent::__construct($core);
    }

    #[Route('/updates', name: 'panel_updates', methods: ['GET', 'POST'])]
    public function index(Request $request): Response
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');

        if ($request->isMethod('POST')) {
            if (!$this->isCsrfTokenValid('updates', (string) $request->request->get('_token'))) {
                throw $this->createAccessDeniedException('Invalid updates CSRF token');
            }
            $action = (string) $request->request->get('action', '');
            try {
                if ('check' === $action) {
                    $state = $this->call('POST', '/api/v1/system/update/check');
                    $error = (string) ($state['error'] ?? '');
                    if ('' !== $error) {
                        $this->addFlash('error', 'Проверка не удалась: '.$error);
                    } elseif (!empty($state['newer'])) {
                        $this->addFlash('success', 'Доступна версия '.(string) ($state['available'] ?? '').'.');
                    } else {
                        $this->addFlash('success', 'Установлена последняя версия.');
                    }
                } elseif ('auto' === $action) {
                    $value = '1' === (string) $request->request->get('auto', '0') ? 'true' : 'false';
                    $this->call('PATCH', '/api/v1/system/config', ['key' => 'updates.auto', 'value' => $value]);
                    $this->addFlash('success', 'true' === $value ? 'Автоматическое обновление включено.' : 'Автоматическое обновление выключено.');
                } elseif ('update' === $action) {
                    $this->call('POST', '/api/v1/system/update');
                    $target = trim((string) $request->request->get('version', ''));

                    return $this->render('admin/updating.html.twig', [
                        'active' => 'updates',
                        'statusUrl' => $this->generateUrl('panel_updates_status'),
                        'updatesUrl' => $this->generateUrl('panel_updates'),
                        'targetVersion' => $target,
                    ]);
                } else {
                    $this->addFlash('error', 'Неизвестное действие.');
                }
            } catch (CoreApiException $e) {
                $this->addFlash('error', 'Не удалось выполнить действие: '.$e->getMessage());
            }

            return $this->redirectToRoute('panel_updates');
        }

        $result = $this->safeCall('GET', '/api/v1/system/update');
        $data = $result['ok'] && \is_array($result['data']) ? $result['data'] : [];
        $check = \is_array($data['check'] ?? null) ? $data['check'] : [];
        $run = \is_array($data['run'] ?? null) ? $data['run'] : [];

        if (!empty($run['running'])) {
            return $this->render('admin/updating.html.twig', [
                'active' => 'updates',
                'statusUrl' => $this->generateUrl('panel_updates_status'),
                'updatesUrl' => $this->generateUrl('panel_updates'),
                'targetVersion' => (string) ($check['available'] ?? ''),
            ]);
        }

        return $this->render('admin/updates.html.twig', [
            'active' => 'updates',
            'error' => $result['ok'] ? null : $result['error'],
            'data' => $data,
            'check' => $check,
            'run' => $run,
            'auto' => !empty($data['auto']),
            'notesHtml' => $this->renderNotes((string) ($check['notes'] ?? '')),
        ]);
    }

    #[Route('/updates/status', name: 'panel_updates_status', methods: ['GET'])]
    public function status(): JsonResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        try {
            return new JsonResponse($this->call('GET', '/api/v1/system/update/status'));
        } catch (CoreApiException $e) {
            return new JsonResponse(['error' => $e->getMessage()], 503);
        }
    }

    /** Safe minimal markdown renderer for the repository changelog section. */
    private function renderNotes(string $markdown): string
    {
        if ('' === trim($markdown)) {
            return '';
        }
        $lines = preg_split('/\R/u', $markdown) ?: [];
        $html = [];
        $inList = false;
        $inline = static function (string $text): string {
            $escaped = htmlspecialchars($text, \ENT_QUOTES | \ENT_SUBSTITUTE, 'UTF-8');
            $escaped = (string) preg_replace('/`([^`]+)`/u', '<code>$1</code>', $escaped);

            return (string) preg_replace('/\*\*([^*]+)\*\*/u', '<strong>$1</strong>', $escaped);
        };
        foreach ($lines as $line) {
            $trim = trim($line);
            if ('' === $trim) {
                if ($inList) {
                    $html[] = '</ul>';
                    $inList = false;
                }
                continue;
            }
            if (1 === preg_match('/^###\s+(.+)$/u', $trim, $match)) {
                if ($inList) {
                    $html[] = '</ul>';
                    $inList = false;
                }
                $html[] = '<h4 class="update-notes__head">'.$inline($match[1]).'</h4>';
                continue;
            }
            if (1 === preg_match('/^[-*]\s+(.+)$/u', $trim, $match)) {
                if (!$inList) {
                    $html[] = '<ul class="update-notes__list">';
                    $inList = true;
                }
                $html[] = '<li>'.$inline($match[1]).'</li>';
                continue;
            }
            if ($inList) {
                $html[] = '</ul>';
                $inList = false;
            }
            $html[] = '<p>'.$inline($trim).'</p>';
        }
        if ($inList) {
            $html[] = '</ul>';
        }

        return implode("\n", $html);
    }
}
