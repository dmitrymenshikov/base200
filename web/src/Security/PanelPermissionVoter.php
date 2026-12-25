<?php

declare(strict_types=1);

namespace App\Security;

use App\Security\Model\PanelUser;
use Symfony\Component\Security\Core\Authentication\Token\TokenInterface;
use Symfony\Component\Security\Core\Authorization\Voter\Voter;

/** Server-side permission checks used by Twig and controllers. */
final class PanelPermissionVoter extends Voter
{
    public const ADMIN = 'PANEL_ADMIN';

    protected function supports(string $attribute, mixed $subject): bool
    {
        return self::ADMIN === $attribute;
    }

    protected function voteOnAttribute(string $attribute, mixed $subject, TokenInterface $token): bool
    {
        $user = $token->getUser();
        if (!$user instanceof PanelUser) {
            return false;
        }

        return self::ADMIN === $attribute && $user->isAdmin();
    }
}
