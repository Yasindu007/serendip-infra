import { PageHeader } from "../../components/Shell";
import { CostView } from "../Costs";
import { InApplication } from "./pages";

export function ApplicationCosts({ project, id }: { project: string; id: string }) {
  return (
    <InApplication project={project} id={id}>
      {() => (
        <>
          <PageHeader title="Costs" />
          <CostView scope={`Application/${id}`} groupBy="component" id="app-cost" title="This month, by app" />
        </>
      )}
    </InApplication>
  );
}
