<?php

declare(strict_types=1);

namespace App\Security\EventListener;

use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\HttpKernel\Event\RequestEvent;
use Symfony\Component\EventDispatcher\EventSubscriberInterface;
use Symfony\Component\HttpKernel\KernelEvents;

/** The panel is a system site: it must not answer on client domains. */
final class PanelHostListener implements EventSubscriberInterface
{
    public function __construct(private readonly string $panelHost)
    {
    }

    public function onRequest(RequestEvent $event): void
    {
        if (!$event->isMainRequest()) {
            return;
        }
        $expected = strtolower($this->panelHost);
        if ('' === $expected) {
            return;
        }
        $host = strtolower($event->getRequest()->getHost());
        // The panel must be reachable by IP:port right after installation,
        // before DNS for panel.domain is configured.
        if (\in_array($host, [$expected, 'localhost', '127.0.0.1'], true) ||
            false !== filter_var($host, FILTER_VALIDATE_IP)) {
            return;
        }
        $event->setResponse(new Response('Not Found', Response::HTTP_NOT_FOUND));
    }

    /** @return array<string, string> */
    public static function getSubscribedEvents(): array
    {
        return [KernelEvents::REQUEST => ['onRequest', 20]];
    }
}
