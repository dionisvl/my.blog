<?php

declare(strict_types=1);

namespace App\Manager;

use App\Dto\AdminLegalDocumentPayload;
use App\Entity\LegalDocument;
use Doctrine\ORM\EntityManagerInterface;

final readonly class AdminLegalDocumentManager
{
    public function __construct(
        private EntityManagerInterface $entityManager,
    ) {
    }

    /**
     * Returns whether the document changed (and got a new version).
     */
    public function update(LegalDocument $document, AdminLegalDocumentPayload $payload): bool
    {
        // Browsers submit textarea line breaks as CRLF; store LF so an unchanged text stays unchanged.
        $bodyMd = str_replace("\r\n", "\n", $payload->bodyMd);

        if (!$document->revise(trim($payload->title), $bodyMd, new \DateTimeImmutable())) {
            return false;
        }

        $this->entityManager->flush();

        return true;
    }
}
