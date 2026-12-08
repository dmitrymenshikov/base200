<?php

declare(strict_types=1);

namespace App\Security\Model\Entity;

use Doctrine\ORM\Mapping as ORM;

#[ORM\Entity]
#[ORM\Table(name: 'panel_login_audit')]
#[ORM\Index(name: 'idx_panel_login_created', columns: ['created_at'])]
class PanelLoginAudit
{
    #[ORM\Id]
    #[ORM\GeneratedValue]
    #[ORM\Column]
    private ?int $id = null;

    #[ORM\Column(length: 128)]
    private string $username;

    #[ORM\Column(length: 64)]
    private string $event;

    #[ORM\Column(length: 64)]
    private string $ip;

    #[ORM\Column]
    private \DateTimeImmutable $createdAt;

    public function __construct(string $username, string $event, string $ip)
    {
        $this->username = $username;
        $this->event = $event;
        $this->ip = $ip;
        $this->createdAt = new \DateTimeImmutable();
    }

    public function getId(): ?int
    {
        return $this->id;
    }

    public function getUsername(): string
    {
        return $this->username;
    }

    public function getEvent(): string
    {
        return $this->event;
    }

    public function getIp(): string
    {
        return $this->ip;
    }

    public function getCreatedAt(): \DateTimeImmutable
    {
        return $this->createdAt;
    }
}
