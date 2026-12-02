<?php

declare(strict_types=1);

namespace App\Entity;

use App\Repository\LegalDocumentRepository;
use Doctrine\DBAL\Types\Types;
use Doctrine\ORM\Mapping as ORM;

/**
 * A public legal text (e.g. the privacy policy) in one locale; Go serves it at /api/legal/{slug}.
 */
#[ORM\Entity(repositoryClass: LegalDocumentRepository::class)]
#[ORM\Table(name: 'legal_documents')]
class LegalDocument
{
    #[ORM\Id]
    #[ORM\Column(type: Types::STRING, length: 64)]
    private string $slug;

    #[ORM\Id]
    #[ORM\Column(type: Types::STRING, length: 8)]
    private string $locale;

    #[ORM\Column(type: Types::STRING, length: 300)]
    private string $title;

    #[ORM\Column(name: 'body_md', type: Types::TEXT)]
    private string $bodyMd;

    #[ORM\Column(type: Types::INTEGER, options: ['default' => 1])]
    private int $version = 1;

    #[ORM\Column(name: 'updated_at', type: Types::DATETIMETZ_IMMUTABLE, options: ['default' => 'CURRENT_TIMESTAMP'])]
    private \DateTimeImmutable $updatedAt;

    public function __construct(string $slug, string $locale, string $title, string $bodyMd)
    {
        $this->slug = $slug;
        $this->locale = $locale;
        $this->title = $title;
        $this->bodyMd = $bodyMd;
        $this->updatedAt = new \DateTimeImmutable();
    }

    public function getSlug(): string
    {
        return $this->slug;
    }

    public function getLocale(): string
    {
        return $this->locale;
    }

    public function getTitle(): string
    {
        return $this->title;
    }

    public function getBodyMd(): string
    {
        return $this->bodyMd;
    }

    public function getVersion(): int
    {
        return $this->version;
    }

    public function getUpdatedAt(): \DateTimeImmutable
    {
        return $this->updatedAt;
    }

    /**
     * Returns whether anything changed; a change bumps the version and the update time.
     */
    public function revise(string $title, string $bodyMd, \DateTimeImmutable $now): bool
    {
        if ($title === $this->title && $bodyMd === $this->bodyMd) {
            return false;
        }

        $this->title = $title;
        $this->bodyMd = $bodyMd;
        ++$this->version;
        $this->updatedAt = $now;

        return true;
    }
}
