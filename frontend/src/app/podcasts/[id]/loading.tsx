import LoadingLayout from "@/components/layout/LoadingLayout";

export default function PodcastDetailLoading() {
  return (
    <LoadingLayout tone="editorial" showBack>
      <div className="podcast-detail-content py-4" role="status">
        <p className="type-secondary">正在加载节目…</p>
      </div>
    </LoadingLayout>
  );
}
