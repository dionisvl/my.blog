<?php

declare(strict_types=1);

namespace App\Twig;

use App\Repository\CommentRepository;
use Symfony\Component\HttpFoundation\Request;
use Symfony\Component\HttpFoundation\RequestStack;
use Twig\Extension\AbstractExtension;
use Twig\Extension\GlobalsInterface;

final class AdminSidebarExtension extends AbstractExtension implements GlobalsInterface
{
    public function __construct(
        private readonly CommentRepository $commentRepository,
        private readonly RequestStack $requestStack,
    ) {
    }

    public function getGlobals(): array
    {
        $request = $this->requestStack->getCurrentRequest();

        if (!$request instanceof Request || !str_starts_with($request->getPathInfo(), '/admin')) {
            return [
                'newCommentsCount' => 0,
            ];
        }

        return [
            'newCommentsCount' => $this->commentRepository->count(['status' => 0]),
        ];
    }
}
