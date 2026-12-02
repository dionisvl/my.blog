<?php

declare(strict_types=1);

namespace App\Repository;

use App\Entity\LegalDocument;
use Doctrine\Bundle\DoctrineBundle\Repository\ServiceEntityRepository;
use Doctrine\Persistence\ManagerRegistry;

/**
 * @extends ServiceEntityRepository<LegalDocument>
 */
final class LegalDocumentRepository extends ServiceEntityRepository
{
    public function __construct(ManagerRegistry $registry)
    {
        parent::__construct($registry, LegalDocument::class);
    }

    /**
     * @return list<LegalDocument>
     */
    public function findAllOrdered(): array
    {
        return $this->findBy([], ['slug' => 'ASC', 'locale' => 'ASC']);
    }

    public function findOne(string $slug, string $locale): ?LegalDocument
    {
        return $this->find(['slug' => $slug, 'locale' => $locale]);
    }
}
