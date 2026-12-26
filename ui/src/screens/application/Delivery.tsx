import { PageHeader } from "../../components/Shell";
import { ApplicationInsights } from "../Insights";
import { InApplication } from "./pages";

export function ApplicationDelivery({ project, id }: { project: string; id: string }) {
  return (
    <InApplication project={project} id={id}>
      {() => (
        <>
          <PageHeader title="Delivery" />
          <ApplicationInsights id={id} />
        </>
      )}
    </InApplication>
  );
}
