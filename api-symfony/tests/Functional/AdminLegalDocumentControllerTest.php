<?php

declare(strict_types=1);

namespace App\Tests\Functional;

use App\Entity\LegalDocument;
use Symfony\Component\HttpFoundation\Request;

final class AdminLegalDocumentControllerTest extends DatabaseWebTestCase
{
    public function testIndexListsDocuments(): void
    {
        $this->createDocument();
        $this->client->loginUser($this->createAdminUser());

        $this->client->request(Request::METHOD_GET, '/admin/documents/');

        $this->assertResponseIsSuccessful();
        $content = (string) $this->client->getResponse()->getContent();
        self::assertStringContainsString('Политика', $content);
        self::assertStringContainsString('/admin/documents/privacy/ru/edit', $content);
    }

    public function testEditViewPostsToUpdate(): void
    {
        $this->createDocument();
        $this->client->loginUser($this->createAdminUser());

        $this->client->request(Request::METHOD_GET, '/admin/documents/privacy/ru/edit');

        $this->assertResponseIsSuccessful();
        $action = self::getContainer()->get('router')->generate('admin_documents_update', ['slug' => 'privacy', 'locale' => 'ru']);
        $this->assertSelectorExists(\sprintf('form[action="%s"][method="POST"]', $action));
        $this->assertSelectorTextContains('textarea[name="body_md"]', 'Второй абзац.');
    }

    public function testUnknownDocumentIsNotFound(): void
    {
        $this->client->loginUser($this->createAdminUser());

        $this->client->request(Request::METHOD_GET, '/admin/documents/privacy/de/edit');

        $this->assertResponseStatusCodeSame(404);
    }

    public function testChangedTextBumpsVersion(): void
    {
        $this->createDocument(new \DateTimeImmutable('2026-01-01 00:00:00+00:00'));
        $this->client->loginUser($this->createAdminUser());

        $this->client->request(Request::METHOD_POST, '/admin/documents/privacy/ru/update', [
            'title' => 'Политика конфиденциальности',
            'body_md' => "Новый текст.\r\n\r\n[Связь](mailto:info@example.com)",
        ]);

        $this->assertResponseRedirects('/admin/documents/');
        $document = $this->reload();
        self::assertSame('Политика конфиденциальности', $document->getTitle());
        self::assertSame("Новый текст.\n\n[Связь](mailto:info@example.com)", $document->getBodyMd());
        self::assertSame(2, $document->getVersion());
        self::assertGreaterThan(new \DateTimeImmutable('2026-01-02'), $document->getUpdatedAt());
    }

    public function testUnchangedSaveKeepsVersionAndDate(): void
    {
        $this->createDocument(new \DateTimeImmutable('2026-01-01 00:00:00+00:00'));
        $this->client->loginUser($this->createAdminUser());

        $this->client->request(Request::METHOD_POST, '/admin/documents/privacy/ru/update', [
            'title' => 'Политика',
            'body_md' => "Первый абзац.\r\n\r\nВторой абзац.",
        ]);

        $this->assertResponseRedirects('/admin/documents/');
        $document = $this->reload();
        self::assertSame(1, $document->getVersion());
        self::assertSame('2026-01-01', $document->getUpdatedAt()->format('Y-m-d'));
    }

    public function testBlankBodyIsRejected(): void
    {
        $this->createDocument();
        $this->client->loginUser($this->createAdminUser());

        $this->client->request(Request::METHOD_POST, '/admin/documents/privacy/ru/update', [
            'title' => 'Политика',
            'body_md' => '',
        ]);

        $this->assertResponseStatusCodeSame(422);
        self::assertSame(1, $this->reload()->getVersion());
    }

    public function testCrossOriginUpdateIsRejected(): void
    {
        $this->createDocument();
        $this->client->loginUser($this->createAdminUser());
        $this->client->setServerParameter('HTTP_ORIGIN', 'https://evil.example');

        $this->client->request(Request::METHOD_POST, '/admin/documents/privacy/ru/update', [
            'title' => 'Чужой',
            'body_md' => 'Чужой текст',
        ]);

        $this->assertResponseStatusCodeSame(403);
        self::assertSame('Политика', $this->reload()->getTitle());
    }

    private function createDocument(?\DateTimeImmutable $updatedAt = null): void
    {
        $document = new LegalDocument('privacy', 'ru', 'Политика', "Первый абзац.\n\nВторой абзац.");

        if (null !== $updatedAt) {
            $this->setPrivate($document, 'updatedAt', $updatedAt);
        }

        $this->em->persist($document);
        $this->em->flush();
    }

    private function reload(): LegalDocument
    {
        $this->em->clear();
        $document = $this->em->find(LegalDocument::class, ['slug' => 'privacy', 'locale' => 'ru']);
        self::assertNotNull($document);

        return $document;
    }
}
