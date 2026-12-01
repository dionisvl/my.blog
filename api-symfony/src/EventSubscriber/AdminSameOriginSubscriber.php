<?php

declare(strict_types=1);

namespace App\EventSubscriber;

use Symfony\Component\EventDispatcher\EventSubscriberInterface;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpKernel\Event\RequestEvent;
use Symfony\Component\HttpKernel\Exception\AccessDeniedHttpException;
use Symfony\Component\HttpKernel\KernelEvents;

/**
 * CSRF protection for every state-changing admin request: the browser-supplied Origin
 * (or Referer when Origin is absent) must be this site. SameSite=Lax alone is not enough
 * because sibling subdomains of the same registrable domain count as same-site.
 */
final class AdminSameOriginSubscriber implements EventSubscriberInterface
{
    private const array SAFE_METHODS = ['GET', 'HEAD', 'OPTIONS'];

    public static function getSubscribedEvents(): array
    {
        // After routing (RouterListener, 32) so the matched route is known; before the firewall (8).
        return [KernelEvents::REQUEST => ['onKernelRequest', 16]];
    }

    public function onKernelRequest(RequestEvent $event): void
    {
        if (!$event->isMainRequest()) {
            return;
        }

        $request = $event->getRequest();
        if (\in_array($request->getMethod(), self::SAFE_METHODS, true) || !self::isAdminRequest($request)) {
            return;
        }

        if (!self::isSameOrigin($request)) {
            throw new AccessDeniedHttpException('Cross-origin request rejected.');
        }
    }

    /**
     * The router decodes the path (/%61dmin/... matches an admin route), so decide by the matched
     * route name and, as a fallback for unmatched requests, by the decoded, case-folded path.
     */
    private static function isAdminRequest(Request $request): bool
    {
        if (str_starts_with((string) $request->attributes->get('_route'), 'admin_')) {
            return true;
        }

        $path = strtolower(rawurldecode($request->getPathInfo()));
        $path = '/'.ltrim($path, '/');

        return '/admin' === $path || str_starts_with($path, '/admin/');
    }

    private static function isSameOrigin(Request $request): bool
    {
        if ('cross-site' === $request->headers->get('Sec-Fetch-Site') || 'same-site' === $request->headers->get('Sec-Fetch-Site')) {
            return false;
        }

        $expected = $request->getSchemeAndHttpHost();
        $origin = (string) $request->headers->get('Origin');
        if ('' !== $origin) {
            return $origin === $expected;
        }

        $referer = $request->headers->get('Referer');

        return null !== $referer && ($referer === $expected || str_starts_with($referer, $expected.'/'));
    }
}
