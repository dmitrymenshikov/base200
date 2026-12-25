<?php

declare(strict_types=1);

namespace App\Security;

use App\Security\Model\PanelUser;
use Symfony\Component\HttpFoundation\RequestStack;
use Symfony\Component\Security\Core\Exception\UnsupportedUserException;
use Symfony\Component\Security\Core\Exception\UserNotFoundException;
use Symfony\Component\Security\Core\User\UserInterface;
use Symfony\Component\Security\Core\User\UserProviderInterface;

/**
 * Rehydrates the operator from the panel session (stored in panel.db), not
 * from a site DBMS. The real credential check happens in CoreLoginAuthenticator.
 */
final class PanelUserProvider implements UserProviderInterface
{
    private const SESSION_KEY = 'panel_user';

    public function __construct(private readonly RequestStack $requests)
    {
    }

    public function loadUserByIdentifier(string $identifier): UserInterface
    {
        $user = $this->current();
        if (null === $user || $user->getUserIdentifier() !== $identifier) {
            throw new UserNotFoundException('Panel session not found');
        }

        return $user;
    }

    public function refreshUser(UserInterface $user): UserInterface
    {
        if (!$user instanceof PanelUser) {
            throw new UnsupportedUserException(\sprintf('Unsupported user class %s', $user::class));
        }
        $current = $this->current();
        if (null === $current) {
            throw new UserNotFoundException('Panel session expired');
        }

        return $current;
    }

    public function supportsClass(string $class): bool
    {
        return PanelUser::class === $class;
    }

    public function current(): ?PanelUser
    {
        $session = $this->requests->getSession();
        if (null === $session || !$session->has(self::SESSION_KEY)) {
            return null;
        }
        /** @var array<string, mixed> $data */
        $data = $session->get(self::SESSION_KEY);

        return PanelUser::fromSession($data);
    }

    public function store(PanelUser $user): void
    {
        $this->requests->getSession()?->set(self::SESSION_KEY, $user->toSession());
    }

    public function clear(): void
    {
        $this->requests->getSession()?->remove(self::SESSION_KEY);
    }
}
