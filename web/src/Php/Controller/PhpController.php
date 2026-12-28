<?php

declare(strict_types=1);

namespace App\Php\Controller;

use App\Core\Exception\CoreApiException;
use App\Resource\AbstractPanelController;
use Symfony\Component\HttpFoundation\RedirectResponse;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;

/**
 * PHP administration: install versions, pick the default, manage extensions.
 * Clients only choose an installed version for their sites; everything on
 * these screens is administrator-only.
 */
final class PhpController extends AbstractPanelController
{
    #[Route('/php/{version}', name: 'panel_php_version', requirements: ['version' => '\d+\.\d+'], methods: ['GET'])]
    public function show(string $version): Response
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $loaded = $this->safeCall('GET', '/api/v1/php/versions/'.$version);
        if (!$loaded['ok'] || !\is_array($loaded['data']) || [] === $loaded['data']) {
            throw $this->createNotFoundException($loaded['error'] ?? 'PHP version not found');
        }
        $modules = $this->safeCall('GET', '/api/v1/php/versions/'.$version.'/modules');
        $rows = $modules['ok'] && \is_array($modules['data']) ? $modules['data'] : [];

        return $this->render('admin/php/version.html.twig', [
            'active' => 'php',
            'version' => $loaded['data'],
            'modules' => $rows,
            'moduleError' => $modules['ok'] ? null : $modules['error'],
            'knownModules' => ['curl', 'gd', 'imagick', 'intl', 'mbstring', 'memcached', 'mysql', 'opcache', 'redis', 'xml', 'zip'],
        ]);
    }

    #[Route('/php/refresh', name: 'panel_php_refresh', methods: ['POST'])]
    public function refreshRegistry(Request $request): RedirectResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $this->requireActionToken($request);
        try {
            $result = $this->call('POST', '/api/v1/php/versions/refresh');
            $this->addFlash('success', 'Метаданные PHP обновлены (записей: '.(int) ($result['updated'] ?? 0).')');
        } catch (CoreApiException $e) {
            $this->addFlash('error', 'Не удалось обновить метаданные: '.$e->getMessage());
        }

        return $this->redirectToRoute('panel_resource_list', ['section' => 'php']);
    }

    #[Route('/php/{version}/install', name: 'panel_php_install', requirements: ['version' => '\d+\.\d+'], methods: ['POST'])]
    public function install(string $version, Request $request): RedirectResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $this->requireActionToken($request);
        try {
            $job = $this->call('POST', '/api/v1/php/versions/'.$version.'/install');
            $this->addFlash('success', \sprintf(
                'Установка PHP %s поставлена в очередь (задание #%d). Статус — в разделе «Задания».',
                $version, (int) ($job['id'] ?? 0),
            ));
        } catch (CoreApiException $e) {
            $this->addFlash('error', $e->getMessage());
        }

        return $this->redirectToRoute('panel_resource_list', ['section' => 'php']);
    }

    #[Route('/php/{version}/update', name: 'panel_php_update', requirements: ['version' => '\d+\.\d+'], methods: ['POST'])]
    public function updatePackages(string $version, Request $request): RedirectResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $this->requireActionToken($request);
        try {
            $job = $this->call('POST', '/api/v1/php/versions/'.$version.'/update');
            $this->addFlash('success', \sprintf(
                'Обновление пакетов PHP %s поставлено в очередь (задание #%d).',
                $version, (int) ($job['id'] ?? 0),
            ));
        } catch (CoreApiException $e) {
            $this->addFlash('error', $e->getMessage());
        }

        return $this->redirectToRoute('panel_resource_list', ['section' => 'php']);
    }

    #[Route('/php/{version}/default', name: 'panel_php_default', requirements: ['version' => '\d+\.\d+'], methods: ['POST'])]
    public function setDefault(string $version, Request $request): RedirectResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $this->requireActionToken($request);
        try {
            $this->call('PATCH', '/api/v1/php/versions/'.$version, ['is_default' => true]);
            $this->addFlash('success', 'PHP '.$version.' назначена версией по умолчанию');
        } catch (CoreApiException $e) {
            $this->addFlash('error', $e->getMessage());
        }

        return $this->redirectToRoute('panel_resource_list', ['section' => 'php']);
    }

    #[Route('/php/{version}/modules/refresh', name: 'panel_php_modules_refresh', requirements: ['version' => '\d+\.\d+'], methods: ['POST'])]
    public function refreshModules(string $version, Request $request): RedirectResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $this->requireActionToken($request);
        try {
            $this->call('POST', '/api/v1/php/versions/'.$version.'/modules/refresh');
            $this->addFlash('success', 'Список модулей PHP '.$version.' обновлён по состоянию системы');
        } catch (CoreApiException $e) {
            $this->addFlash('error', $e->getMessage());
        }

        return $this->redirectToRoute('panel_php_version', ['version' => $version]);
    }

    #[Route('/php/{version}/modules', name: 'panel_php_module_install', requirements: ['version' => '\d+\.\d+'], methods: ['POST'])]
    public function installModule(string $version, Request $request): RedirectResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $this->requireActionToken($request);
        $name = trim((string) $request->request->get('name', ''));
        if ('' === $name || 1 !== preg_match('/^[a-z0-9][a-z0-9_-]{0,39}$/', $name)) {
            $this->addFlash('error', 'Некорректное имя модуля');
        } else {
            try {
                $job = $this->call('POST', '/api/v1/php/versions/'.$version.'/modules', ['name' => $name]);
                $this->addFlash('success', \sprintf(
                    'Установка модуля %s для PHP %s поставлена в очередь (задание #%d).',
                    $name, $version, (int) ($job['id'] ?? 0),
                ));
            } catch (CoreApiException $e) {
                $this->addFlash('error', $e->getMessage());
            }
        }

        return $this->redirectToRoute('panel_php_version', ['version' => $version]);
    }

    #[Route('/php/{version}/modules/{name}/toggle', name: 'panel_php_module_toggle',
        requirements: ['version' => '\d+\.\d+', 'name' => '[a-z0-9][a-z0-9_-]{0,39}'], methods: ['POST'])]
    public function toggleModule(string $version, string $name, Request $request): RedirectResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $this->requireActionToken($request);
        $enable = '1' === (string) $request->request->get('enabled', '1');
        try {
            $this->call('PATCH', '/api/v1/php/versions/'.$version.'/modules/'.$name, ['enabled' => $enable]);
            $this->addFlash('success', \sprintf('Модуль %s %s', $name, $enable ? 'включён' : 'выключен'));
        } catch (CoreApiException $e) {
            $this->addFlash('error', $e->getMessage());
        }

        return $this->redirectToRoute('panel_php_version', ['version' => $version]);
    }

    #[Route('/php/{version}/modules/{name}/remove', name: 'panel_php_module_remove',
        requirements: ['version' => '\d+\.\d+', 'name' => '[a-z0-9][a-z0-9_-]{0,39}'], methods: ['POST'])]
    public function removeModule(string $version, string $name, Request $request): RedirectResponse
    {
        $this->denyAccessUnlessGranted('ROLE_ADMIN');
        $this->requireActionToken($request);
        try {
            $job = $this->call('DELETE', '/api/v1/php/versions/'.$version.'/modules/'.$name);
            $this->addFlash('success', \sprintf(
                'Удаление модуля %s поставлено в очередь (задание #%d).',
                $name, (int) ($job['id'] ?? 0),
            ));
        } catch (CoreApiException $e) {
            $this->addFlash('error', $e->getMessage());
        }

        return $this->redirectToRoute('panel_php_version', ['version' => $version]);
    }

    private function requireActionToken(Request $request): void
    {
        if (!$this->isCsrfTokenValid('action', (string) $request->request->get('_token'))) {
            throw $this->createAccessDeniedException('Invalid CSRF token');
        }
    }
}
