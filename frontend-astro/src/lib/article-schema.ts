// Structured data of article pages. No Astro imports, so it runs under plain `node --test`.

export interface BlogPostingInput {
  url: string;
  headline: string;
  description: string;
  image?: string;
  lang?: string;
  author?: string;
  published: string;
  modified?: string;
  siteUrl: string;
}

/** True when the last change falls on a later UTC day than the publication. */
export function updatedLater(published: string, updated: string): boolean {
  return (
    new Date(updated).toISOString().slice(0, 10) >
    new Date(published).toISOString().slice(0, 10)
  );
}

export function blogPosting(input: BlogPostingInput) {
  return {
    "@context": "https://schema.org",
    "@type": "BlogPosting",
    mainEntityOfPage: input.url,
    headline: input.headline,
    description: input.description,
    image: input.image,
    inLanguage: input.lang,
    datePublished: input.published,
    dateModified: input.modified,
    author: input.author
      ? { "@type": "Person", name: input.author }
      : undefined,
    publisher: {
      "@type": "Organization",
      name: "Web3 Blog",
      url: input.siteUrl,
    },
  };
}

/** JSON for an inline script: an escaped `<` means text such as `</script>` cannot close the element. */
export function jsonLd(value: unknown): string {
  return JSON.stringify(value).replace(/</g, "\\u003c");
}
