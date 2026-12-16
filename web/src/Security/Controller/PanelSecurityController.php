<?php

declare(strict_types=1);

namespace App\Security\Controller;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;
use App\Security\Model\PanelUser;
use App\Security\PanelUserProvider;
use App\Security\Service\ThemePreference;
use Symfony\Bundle\FrameworkBundle\Controller\AbstractController;
use Symfony\Component\HttpFoundation\JsonResponse;
use Symfony\Component\HttpFoundation\RedirectResponse;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;
use Symfony\Component\Security\Http\Authentication\AuthenticationUtils;

final class PanelSecurityController extends AbstractController
{
    public function __construct(
        private readonly PanelUserProvider $users,
        private readonly CoreApi $core,
    ) {
    }

    /** One step: login/password are checked by CoreLoginAuthenticator. */
    #[Route('/login', name: 'panel_login', methods: ['GET', 'POST'])]
    public function login(AuthenticationUtils $authenticationUtils): Response
    {
        if (null !== $this->users->current()) {
            return $this->redirectToRoute('panel_home');
        }

        return $this->render('auth/login.html.twig', [
            'last_username' => $authenticationUtils->getLastUsername(),
            'error' => $authenticationUtils->getLastAuthenticationError()?->getMessageKey(),
        ]);
    }

    #[Route('/logout', name: 'panel_logout', methods: ['GET'])]
    public function logout(): never
    {
        throw new \LogicException('This route is intercepted by the panel firewall logout handler.');
    }

    #[Route('/theme', name: 'panel_theme', methods: ['POST'])]
    public function theme(Request $request, ThemePreference $theme): Response
    {
        if (!$this->isCsrfTokenValid('theme', (string) $request->request->get('_theme_token'))) {
            throw $this->createAccessDeniedException('Invalid CSRF token');
        }
        $value = (string) $request->request->get('theme', 'dark');
        if (!\in_array($value, ['dark', 'light'], true)) {
            $value = 'dark';
        }
        // PdoSessionHandler holds a SQLite write transaction for the whole
        // session. Close it explicitly before touching panel.db; the session
        // cookie stays intact and the rest of the request does not need it.
        if (\PHP_SESSION_ACTIVE === session_status()) {
            session_write_close();
        }
        $theme->set($value);
        $wantsJson = str_contains((string) $request->headers->get('Accept', ''), 'application/json')
            || $request->isXmlHttpRequest();
        if ($wantsJson) {
            return new JsonResponse(['ok' => true, 'theme' => $value]);
        }
        $returnTo = (string) $request->request->get('return_to', '/');
        if ('' === $returnTo || !str_starts_with($returnTo, '/') || str_starts_with($returnTo, '//')) {
            $returnTo = '/';
        }

        return new RedirectResponse($returnTo);
    }

    #[Route('/profile', name: 'panel_profile', methods: ['GET', 'POST'])]
    public function profile(Request $request): Response
    {
        $user = $this->users->current();
        if (!$user instanceof PanelUser) {
            return $this->redirectToRoute('panel_login');
        }

        $error = null;
        if ('POST' === $request->getMethod()) {
            $token = (string) $request->request->get('_token', '');
            if (!$this->isCsrfTokenValid('profile-password', $token)) {
                $error = 'Форма устарела — обновите страницу и попробуйте снова.';
            } else {
                $current = (string) $request->request->get('current_password', '');
                $new = (string) $request->request->get('new_password', '');
                $confirm = (string) $request->request->get('confirm_password', '');
                if ('' === $current || '' === $new) {
                    $error = 'Укажите текущий и новый пароль.';
                } elseif ($new !== $confirm) {
                    $error = 'Новый пароль и подтверждение не совпадают.';
                } elseif (\strlen($new) < 8) {
                    $error = 'Новый пароль должен быть не короче 8 символов.';
                } else {
                    try {
                        $this->core->request('POST', '/api/v1/auth/password', [
                            'user_id' => $user->coreId,
                            'current_password' => $current,
                            'new_password' => $new,
                        ], $user->coreToken);
                        $this->addFlash('success', 'Пароль изменён. В других сессиях вход больше не действует.');

                        return $this->redirectToRoute('panel_profile');
                    } catch (CoreApiException $e) {
                        $error = 'Не удалось сменить пароль: '.$e->getMessage();
                    }
                }
            }
        }

        // File access is part of the account: show the UNIX login and home so
        // a client knows what to use for SFTP/SSH without an admin telling them.
        $access = [];
        try {
            $me = $this->core->request('GET', '/api/v1/users/'.$user->coreId, null, $user->coreToken);
            if (\is_array($me)) {
                $access = $me;
            }
        } catch (CoreApiException) {
            // The profile still renders; the card shows "not configured".
        }

        return $this->render('admin/profile.html.twig', [
            'active' => 'profile',
            'operator' => $user,
            'access' => $access,
            'error' => $error,
        ]);
    }
}
