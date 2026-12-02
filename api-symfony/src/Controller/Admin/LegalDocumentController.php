<?php

declare(strict_types=1);

namespace App\Controller\Admin;

use App\Dto\AdminLegalDocumentPayload;
use App\Entity\LegalDocument;
use App\Manager\AdminLegalDocumentManager;
use App\Repository\LegalDocumentRepository;
use Symfony\Bundle\FrameworkBundle\Controller\AbstractController;
use Symfony\Component\HttpFoundation\RedirectResponse;
use Symfony\Component\HttpFoundation\Response;
use Symfony\Component\HttpKernel\Attribute\MapRequestPayload;
use Symfony\Component\Routing\Attribute\Route;
use Symfony\Component\Security\Http\Attribute\IsGranted;

#[IsGranted('ROLE_ADMIN')]
final class LegalDocumentController extends AbstractController
{
    private const array REQUIREMENTS = ['slug' => '[a-z0-9-]+', 'locale' => '[a-z]{2}'];

    public function __construct(
        private readonly LegalDocumentRepository $documentRepository,
        private readonly AdminLegalDocumentManager $documentManager,
    ) {
    }

    #[Route('/admin/documents/', name: 'admin_documents_index')]
    public function index(): Response
    {
        return $this->render('admin/documents/index.html.twig', [
            'documents' => $this->documentRepository->findAllOrdered(),
        ]);
    }

    #[Route('/admin/documents/{slug}/{locale}/edit', name: 'admin_documents_edit', requirements: self::REQUIREMENTS)]
    public function edit(string $slug, string $locale): Response
    {
        return $this->render('admin/documents/edit.html.twig', [
            'document' => $this->findDocument($slug, $locale),
        ]);
    }

    #[Route('/admin/documents/{slug}/{locale}/update', name: 'admin_documents_update', requirements: self::REQUIREMENTS, methods: ['POST'])]
    public function update(string $slug, string $locale, #[MapRequestPayload] AdminLegalDocumentPayload $payload): RedirectResponse
    {
        $document = $this->findDocument($slug, $locale);

        $message = $this->documentManager->update($document, $payload)
            ? \sprintf('Документ сохранён, версия %d.', $document->getVersion())
            : 'Изменений нет, версия прежняя.';
        $this->addFlash('success', $message);

        return $this->redirectToRoute('admin_documents_index');
    }

    private function findDocument(string $slug, string $locale): LegalDocument
    {
        return $this->documentRepository->findOne($slug, $locale)
            ?? throw $this->createNotFoundException('Document not found');
    }
}
