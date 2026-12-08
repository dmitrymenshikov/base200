<?php

declare(strict_types=1);

namespace App\Security\Model\Entity;

use Doctrine\DBAL\Types\Types;
use Doctrine\ORM\Mapping as ORM;

#[ORM\Entity]
#[ORM\Table(name: 'panel_user_settings')]
class PanelUserSettings
{
    #[ORM\Id]
    #[ORM\Column(length: 128)]
    private string $username;

    // Inert legacy columns: kept only so the existing panel.db schema stays
    // valid. No code reads or writes them.
    #[ORM\Column(length: 128, nullable: true)]
    private ?string $twoFactorSecret = null;

    #[ORM\Column]
    private bool $twoFactorEnabled = false;

    #[ORM\Column(length: 16)]
    private string $theme = 'dark';

    #[ORM\Column(length: 8)]
    private string $locale = 'ru';

    #[ORM\Column]
    private \DateTimeImmutable $updatedAt;

    #[ORM\Column(type: Types::DATETIME_IMMUTABLE, nullable: true)]
    private ?\DateTimeImmutable $dashboardAttentionDismissedAt = null;

    /** @var list<string> */
    #[ORM\Column(type: Types::JSON)]
    private array $dashboardAttentionSeen = [];

    public function __construct(string $username)
    {
        $this->username = $username;
        $this->updatedAt = new \DateTimeImmutable();
    }

    public function getUsername(): string
    {
        return $this->username;
    }

    public function getTheme(): string
    {
        return $this->theme;
    }

    public function setTheme(string $theme): void
    {
        $this->theme = $theme;
        $this->touch();
    }

    public function getDashboardAttentionDismissedAt(): ?\DateTimeImmutable
    {
        return $this->dashboardAttentionDismissedAt;
    }

    public function setDashboardAttentionDismissedAt(\DateTimeImmutable $at): void
    {
        $this->dashboardAttentionDismissedAt = $at;
        $this->touch();
    }

    /** @return list<string> */
    public function getDashboardAttentionSeen(): array
    {
        return $this->dashboardAttentionSeen;
    }

    /** @param list<string> $ids */
    public function setDashboardAttentionSeen(array $ids): void
    {
        $this->dashboardAttentionSeen = array_values(array_unique($ids));
        $this->touch();
    }

    private function touch(): void
    {
        $this->updatedAt = new \DateTimeImmutable();
    }
}
