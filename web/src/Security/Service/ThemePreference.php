<?php

declare(strict_types=1);

namespace App\Security\Service;

use App\Security\Model\Entity\PanelUserSettings;
use App\Security\PanelUserProvider;
use Doctrine\ORM\EntityManagerInterface;

/** Per-user panel theme persisted in panel.db (panel_user_settings.theme). */
final class ThemePreference
{
    private const THEMES = ['dark', 'light'];

    public function __construct(
        private readonly EntityManagerInterface $em,
        private readonly PanelUserProvider $users,
    ) {
    }

    public function current(): string
    {
        $user = $this->users->current();
        if (null === $user) {
            return 'dark';
        }
        try {
            $settings = $this->em->getRepository(PanelUserSettings::class)->find($user->username);
        } catch (\Throwable) {
            // A missing legacy table must never make the panel unusable.
            return 'dark';
        }
        $theme = $settings?->getTheme() ?? 'dark';

        return \in_array($theme, self::THEMES, true) ? $theme : 'dark';
    }

    public function set(string $theme): void
    {
        if (!\in_array($theme, self::THEMES, true)) {
            return;
        }
        $user = $this->users->current();
        if (null === $user) {
            return;
        }
        $settings = $this->em->getRepository(PanelUserSettings::class)->find($user->username);
        if (null === $settings) {
            $settings = new PanelUserSettings($user->username);
            $this->em->persist($settings);
        }
        $settings->setTheme($theme);
        $this->em->flush();
    }
}
