<?php

declare(strict_types=1);

namespace App\Security;

use App\Core\CoreApi;
use App\Core\Exception\CoreApiException;
use App\Security\Model\PanelUser;
use Symfony\Component\HttpFoundation\RedirectResponse;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Generator\UrlGeneratorInterface;
use Symfony\Component\Security\Core\Authentication\Token\TokenInterface;
use Symfony\Component\Security\Core\Exception\AuthenticationException;
use Symfony\Component\Security\Core\Exception\BadCredentialsException;
use Symfony\Component\Security\Core\Exception\CustomUserMessageAuthenticationException;
use Symfony\Component\Security\Http\SecurityRequestAttributes;
use Symfony\Component\Security\Core\Exception\UserNotFoundException;
use Symfony\Component\Security\Http\Authenticator\AbstractAuthenticator;
use Symfony\Component\Security\Http\Authenticator\Passport\Badge\UserBadge;
use Symfony\Component\Security\Http\Authenticator\Passport\Passport;
use Symfony\Component\Security\Http\Authenticator\Passport\SelfValidatingPassport;
use Symfony\Component\Security\Http\EntryPoint\AuthenticationEntryPointInterface;
use Symfony\Component\Security\Http\Util\TargetPathTrait;

/**
 * Form login against the Go core API. Credentials are forwarded to
 * POST /api/v1/auth/login; the panel itself never stores a password.
 */
final class CoreLoginAuthenticator extends AbstractAuthenticator implements AuthenticationEntryPointInterface
{
    use TargetPathTrait;

    public function __construct(
        private readonly CoreApi $core,
        private readonly PanelUserProvider $users,
        private readonly UrlGeneratorInterface $urls,
    ) {
    }

    public function supports(Request $request): bool
    {
        return $request->isMethod('POST') && 'panel_login' === $request->attributes->get('_route');
    }

    public function authenticate(Request $request): Passport
    {
        $username = trim((string) ($request->request->get('username') ?? $request->request->get('email') ?? ''));
        $password = (string) ($request->request->get('password') ?? '');
        if ('' === $username || '' === $password) {
            throw new BadCredentialsException('Username and password are required.');
        }

        try {
            $result = $this->core->login($username, $password);
        } catch (CoreApiException $e) {
            if (502 === $e->statusCode) {
                throw new CustomUserMessageAuthenticationException('Панель не может связаться с ядром Base200. Проверьте состояние сервиса base200d.');
            }
            throw new CustomUserMessageAuthenticationException('Неверный логин или пароль.');
        }

        $info = $result['user'] ?? [];
        $user = new PanelUser(
            (string) ($info['username'] ?? $username),
            (string) ($info['role'] ?? 'user'),
            (string) $result['token'],
            (int) ($info['id'] ?? 0),
        );
        if (!$user->isAdmin() && 'user' !== $user->role) {
            throw new UserNotFoundException('Unsupported core role '.$user->role);
        }

        $this->users->store($user);

        return new SelfValidatingPassport(new UserBadge($user->username, static fn () => $user));
    }

    public function onAuthenticationSuccess(Request $request, TokenInterface $token, string $firewallName): ?Response
    {
        $target = $this->getTargetPath($request->getSession(), $firewallName);
        $this->removeTargetPath($request->getSession(), $firewallName);

        return new RedirectResponse($target ?? $this->urls->generate('panel_home'));
    }

    public function onAuthenticationFailure(Request $request, AuthenticationException $exception): ?Response
    {
        // Symfony 7 removed Security::AUTHENTICATION_ERROR; the replacement
        // lives in security-http and is the key AuthenticationUtils reads.
        $request->getSession()->set(SecurityRequestAttributes::AUTHENTICATION_ERROR, $exception);

        return new RedirectResponse($this->urls->generate('panel_login'));
    }

    public function getLoginUrl(Request $request): string
    {
        return $this->urls->generate('panel_login');
    }

    public function start(Request $request, ?AuthenticationException $authException = null): Response
    {
        // Remember where the operator wanted to go; after a one-step login
        // onAuthenticationSuccess() sends them straight back there.
        if ('GET' === $request->getMethod() && $request->hasSession()) {
            $this->saveTargetPath($request->getSession(), 'panel', $request->getUri());
        }

        return new RedirectResponse($this->urls->generate('panel_login'));
    }
}
