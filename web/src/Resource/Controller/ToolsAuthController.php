<?php

declare(strict_types=1);

namespace App\Resource\Controller;

use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\Routing\Attribute\Route;
use Symfony\Component\Security\Core\Authentication\Token\Storage\TokenStorageInterface;

/**
 * Internal endpoint for nginx auth_request. A 2xx answer means the visitor
 * has a valid panel session; 401 makes nginx deny access to phpMyAdmin and
 * phpPgAdmin. The route is public at the firewall level so an unauthenticated
 * visitor gets a clean 401 instead of a redirect (which nginx reports as 500).
 */
final class ToolsAuthController
{
    public function __construct(private readonly TokenStorageInterface $tokens)
    {
    }

    // nginx auth_request inherits the method of the original request, so a
    // phpMyAdmin login POST asks this endpoint with POST as well. Restricting
    // the route to GET made every login fail with 405 in the auth subrequest.
    #[Route('/base200-tools-auth', name: 'panel_tools_auth', methods: ['GET', 'POST', 'HEAD', 'PUT', 'PATCH', 'DELETE'])]
    public function __invoke(): Response
    {
        // Symfony 7.4 tokens do not all expose isAuthenticated(); the panel
        // role is only present on a token created by a successful login.
        $token = $this->tokens->getToken();
        if (null === $token || !\in_array('ROLE_PANEL', $token->getRoleNames(), true)) {
            return new Response('', Response::HTTP_UNAUTHORIZED);
        }

        return new Response('', Response::HTTP_OK);
    }
}
