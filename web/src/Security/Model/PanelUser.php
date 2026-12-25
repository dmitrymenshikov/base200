<?php

declare(strict_types=1);

namespace App\Security\Model;

use Symfony\Component\Security\Core\User\UserInterface;

/** The authenticated panel operator, mirrored from the core API. */
final class PanelUser implements UserInterface
{
    public function __construct(
        public readonly string $username,
        public readonly string $role,
        public readonly string $coreToken,
        public readonly int $coreId = 0,
    ) {
    }

    public function getUserIdentifier(): string
    {
        return $this->username;
    }

    /** @return list<string> */
    public function getRoles(): array
    {
        $roles = ['ROLE_PANEL'];
        if ('admin' === $this->role) {
            $roles[] = 'ROLE_ADMIN';
        } else {
            $roles[] = 'ROLE_USER';
        }

        return $roles;
    }

    public function isAdmin(): bool
    {
        return 'admin' === $this->role;
    }

    public function eraseCredentials(): void
    {
        // The core token is kept for API calls, never exposed to templates.
    }

    /** @return array<string, mixed> */
    public function toSession(): array
    {
        return [
            'username' => $this->username,
            'role' => $this->role,
            'core_token' => $this->coreToken,
            'core_id' => $this->coreId,
        ];
    }

    /** @param array<string, mixed> $data */
    public static function fromSession(array $data): self
    {
        return new self(
            (string) ($data['username'] ?? ''),
            (string) ($data['role'] ?? 'user'),
            (string) ($data['core_token'] ?? ''),
            (int) ($data['core_id'] ?? 0),
        );
    }
}
