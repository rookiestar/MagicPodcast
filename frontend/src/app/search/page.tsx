"use client";

import SearchSidebar from "@/components/SearchSidebar";
import { SimplePageLayout } from "@/components/layout/PageLayout";
import { SEARCH_INPUT_ID } from "@/components/search/SearchSidebarHeader";

export default function SearchPage() {
  return (
    <SimplePageLayout
      maxWidth={false}
      rootClassName="editorial-page-shell"
      showSearchSidebar={false}
      onSearchClick={() => document.getElementById(SEARCH_INPUT_ID)?.focus()}
    >
      <SearchSidebar isOpen standalone />
    </SimplePageLayout>
  );
}
